package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// A managed domain that replaces a removed primary is different from an
// additional SAN or vhost. Do not guess if multiple domains are present.
type domainSwitch struct {
	Action                                      string `json:"action"`
	From, Domain, Deployment, Version, DomainID string
	Agent                                       string `json:"axottle_expected_agent_id"`
	Deadline                                    int64
}

var errDomainBusy = errors.New("Домен используется активным Flow или нода занята. Завершите операцию и повторите проверку.")
var errDomainChanged = errors.New("Изменилась привязка домена или сайта. Обновите карточку ноды.")

func (a *APIPlane) activateNodeDomain(w http.ResponseWriter, r *http.Request, node, id string, auto bool) bool {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return true
	}
	project, code := a.verifyNodeAccess(r.Context(), op, r, node)
	if code != 200 || !op.Can("nodes.operate") {
		if code == 200 {
			code = 403
		}
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return true
	}
	task, domain, e := a.queueDomainSwitch(r.Context(), op, project, node, id)
	if e == nil && domain == "" && auto {
		return false
	}
	if e == nil && domain == "" {
		e = errDomainChanged
	}
	code = 409
	if e == nil && task != "" {
		_, _, _, e = a.waitAgentTask(r.Context(), node, task, 40*time.Second)
		code = 502
	}
	a.recordAudit(r.Context(), op, "domain.activate", "node", node, domain, "Смена основного домена ноды", e == nil)
	if e != nil {
		var dbErr interface{ SQLState() string }
		if errors.As(e, &dbErr) {
			e = errors.New("Не удалось сохранить смену домена. Проверьте привязки и повторите операцию.")
		}
		writeJSON(w, code, map[string]any{"ok": false, "error": e.Error(), "task_id": task})
		return true
	}
	if auto {
		return false
	}
	writeJSON(w, 200, map[string]any{"ok": true, "domain": domain, "task_id": task})
	return true
}

func (a *APIPlane) queueDomainSwitch(ctx context.Context, op *Operator, project, node, id string) (string, string, error) {
	tx, e := a.db.BeginTx(ctx, nil)
	if e != nil {
		return "", "", e
	}
	defer tx.Rollback()
	q := domainSwitch{Action: "site_rebind", DomainID: id, Deadline: time.Now().Unix() + 90}
	var single, managed, ready, held, busy bool
	e = tx.QueryRowContext(ctx, `SELECT lower(n.domain),d.domain,d.managed,d.dns_ready,
 NOT EXISTS(SELECT FROM node_domains WHERE node_id=n.id AND id<>d.id)
 FROM nodes n JOIN node_domains d ON d.node_id=n.id
 WHERE n.id=$1 AND n.project_id=$2 AND n.status<>'removed' AND n.management_mode IS DISTINCT FROM 'agentless' AND d.id=$3 FOR UPDATE OF n,d`, node, project, id).Scan(&q.From, &q.Domain, &managed, &ready, &single)
	if e != nil {
		return "", "", errDomainChanged
	}
	if q.Domain == q.From || !managed || !single {
		return "", "", nil
	}
	if !op.Can("nodes.edit") {
		return "", "", errors.New("Для смены основного домена нужны права на изменение ноды.")
	}
	if !ready {
		return "", "", errors.New("Сначала проверьте DNS нового домена.")
	}
	e = tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,84)),
 EXISTS(SELECT FROM node_config_contributions WHERE node_id=$2 AND status='active')
 OR EXISTS(SELECT FROM nodes WHERE id<>$2 AND status<>'removed' AND lower(domain)=$3)`, project, node, q.Domain).Scan(&held, &busy)
	if e != nil {
		return "", "", e
	}
	if !held || busy {
		return "", "", errDomainBusy
	}
	if e = checkSiteQueue(ctx, tx, node); e != nil {
		return "", "", e
	}
	var count int
	e = tx.QueryRowContext(ctx, `SELECT count(*) FROM decoy_site_deployments WHERE node_id=$1 AND enabled`, node).Scan(&count)
	if e != nil {
		return "", "", e
	}
	if count == 0 {
		// With no site to reload only promote a production certificate issued by
		// this node for this name, never a remote 443 inspection or a test.
		var expiry time.Time
		e = tx.QueryRowContext(ctx, `SELECT (result_json->>'expires_at')::timestamptz FROM agent_tasks
 WHERE node_id=$1 AND kind='cert.issue' AND status='succeeded' AND result_json->>'domain'=$2
 AND result_json->>'test'='false' AND result_json->>'cert_path'='/etc/letsencrypt/live/'||$2||'/fullchain.pem'
 ORDER BY finished_at DESC LIMIT 1`, node, q.Domain).Scan(&expiry)
		if e != nil || time.Until(expiry) <= 0 {
			return "", "", errors.New("Выпустите действующий сертификат нового домена.")
		}
		if e = promoteNodeDomain(ctx, tx, node, q, expiry, "Let's Encrypt", ""); e != nil {
			return "", "", e
		}
		return "", q.Domain, tx.Commit()
	}
	if !op.Can("selfsteal.manage") {
		return "", "", errors.New("Для переноса сайта нужны права управления SelfSteal.")
	}
	if count != 1 {
		return "", "", errDomainChanged
	}
	e = tx.QueryRowContext(ctx, `SELECT id,metadata_json->>'active_version' FROM decoy_site_deployments
 WHERE node_id=$1 AND domain=$2 AND enabled AND web_server='nginx' AND deploy_status='deployed' FOR UPDATE`, node, q.From).Scan(&q.Deployment, &q.Version)
	if e != nil || q.Version == "" {
		return "", "", errDomainChanged
	}
	e = tx.QueryRowContext(ctx, `SELECT id FROM agents WHERE node_id=$1 AND status='online' AND last_heartbeat_at>now()-interval '2 minutes' ORDER BY last_heartbeat_at DESC LIMIT 1`, node).Scan(&q.Agent)
	if e != nil {
		return "", "", errors.New("Для переноса сайта нужен подключённый агент.")
	}
	task := "tk_" + randomHex(12)
	data, e := json.Marshal(q)
	if e != nil {
		return "", "", e
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO agent_tasks(id,node_id,kind,payload_json,status,created_by) VALUES($1,$2,'webserver.config',$3::jsonb,'pending',$4)`, task, node, string(data), op.Username)
	if e != nil {
		return "", "", e
	}
	return task, q.Domain, tx.Commit()
}

func promoteNodeDomain(ctx context.Context, tx *sql.Tx, node string, q domainSwitch, expiry time.Time, issuer, serial string) error {
	res, e := tx.ExecContext(ctx, `UPDATE nodes n SET domain=d.domain,domain_source='',dns_mode=d.dns_mode,cert_mode='auto_issue',
 cert_issuer=$5,cert_serial_hex=$6,cert_checked_at=now(),cert_not_after=$7,cert_days_left=$8,cert_last_error='',
 cert_dns_names=ARRAY[d.domain]::text[],cert_source='file:/etc/letsencrypt/live/'||d.domain||'/fullchain.pem',updated_at=now()
 FROM node_domains d WHERE n.id=$1 AND d.node_id=n.id AND d.id=$2 AND d.domain=$3 AND lower(n.domain)=$4 AND d.managed AND n.status<>'removed'`, node, q.DomainID, q.Domain, q.From, issuer, serial, expiry, int(time.Until(expiry).Hours()/24))
	if e != nil {
		return e
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errDomainChanged
	}
	_, e = tx.ExecContext(ctx, `UPDATE node_domains SET cert_mode='auto_issue',cert_issuer=$2,cert_checked_at=now(),cert_not_after=$3,cert_last_error='',updated_at=now() WHERE id=$1`, q.DomainID, issuer, expiry)
	return e
}

// Complete in the task-result transaction even if the browser disconnected.
func finishDomainSwitch(ctx context.Context, tx *sql.Tx, node, task, agent, raw string) (string, error) {
	var payload []byte
	if e := tx.QueryRowContext(ctx, `SELECT payload_json FROM agent_tasks WHERE id=$1 AND node_id=$2`, task, node).Scan(&payload); e != nil {
		return "", e
	}
	var q domainSwitch
	if json.Unmarshal(payload, &q) != nil || q.Action != "site_rebind" {
		return "succeeded", nil
	}
	var result struct {
		Applied, Valid                              bool
		Domain, Deployment, Version, Issuer, Serial string
		Expires                                     time.Time `json:"expires_at"`
	}
	fail := func() (string, error) {
		_, e := tx.ExecContext(ctx, `UPDATE agent_tasks SET status='failed',error_message=$2 WHERE id=$1`, task, errDomainChanged.Error())
		return "failed", e
	}
	if json.Unmarshal([]byte(raw), &result) != nil || !result.Applied || !result.Valid || agent != q.Agent || q.Agent == "" ||
		q.Domain != result.Domain || q.Deployment != result.Deployment || q.Version != result.Version || time.Until(result.Expires) <= 0 {
		return fail()
	}
	var exists bool
	if e := tx.QueryRowContext(ctx, `SELECT true FROM nodes n JOIN node_domains d ON d.node_id=n.id
 WHERE n.id=$1 AND lower(n.domain)=$2 AND n.status<>'removed' AND d.id=$3 AND d.domain=$4 AND d.managed FOR UPDATE OF n,d`, node, q.From, q.DomainID, q.Domain).Scan(&exists); e != nil {
		if errors.Is(e, sql.ErrNoRows) {
			return fail()
		}
		return "", e
	}
	res, e := tx.ExecContext(ctx, `UPDATE decoy_site_deployments SET domain=$3,metadata_json=metadata_json||jsonb_build_object('previous_domain',$4::text),updated_at=now(),last_checked_at=now() WHERE id=$1 AND node_id=$2 AND domain=$4 AND enabled AND metadata_json->>'active_version'=$5`, q.Deployment, node, q.Domain, q.From, q.Version)
	if e != nil {
		return "", e
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fail()
	}
	return "succeeded", promoteNodeDomain(ctx, tx, node, q, result.Expires, result.Issuer, result.Serial)
}

func (a *APIPlane) domainEdit(w http.ResponseWriter, r *http.Request, node string) *sql.Tx {
	ctx := r.Context()
	tx, e := a.db.BeginTx(ctx, nil)
	if e == nil {
		var id string
		if e = tx.QueryRowContext(ctx, `SELECT id FROM nodes WHERE id=$1 FOR UPDATE`, node).Scan(&id); e == nil {
			e = checkSiteQueue(ctx, tx, node)
		}
		if e == nil {
			return tx
		}
		tx.Rollback()
	}
	writeJSON(w, 409, map[string]string{"error": errDomainBusy.Error()})
	return nil
}
