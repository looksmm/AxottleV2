package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
	"github.com/looksmm/AxottleV2-sdk/tcprelay"
)

// The directory and the card use the same observation. A pending probe
// supersedes the last successful measurement, but keeps its date for context.
const relayObservation = `
 LEFT JOIN LATERAL (
   SELECT t.finished_at,t.status,t.result_json,
     max(t.finished_at) FILTER(WHERE t.status='succeeded' AND t.result_json->>'verified'='true') OVER () AS last_success
   FROM agent_tasks t
   WHERE t.node_id=r.node_id AND (t.agent_id=a.id OR t.agent_id IS NULL AND t.status='pending')
     AND t.kind='relay.inspect' AND t.created_by='axottle-watch'
     AND (t.payload_json->'site') IS NOT DISTINCT FROM r.site AND coalesce(t.payload_json->>'backend','systemd')=r.backend
     AND t.created_at>=a.enrolled_at AND t.created_at>=r.updated_at
   ORDER BY t.created_at DESC,t.id DESC LIMIT 1
 ) w ON true
 CROSS JOIN LATERAL (
   SELECT CASE
    WHEN NOT ` + nodeOnline + ` THEN 'offline'
    WHEN r.state<>'verified' THEN 'unknown'
    WHEN w.status IN ('pending','leased','running') THEN 'pending'
    WHEN w.finished_at IS NULL OR w.status NOT IN ('succeeded','failed') THEN 'unknown'
    WHEN w.finished_at NOT BETWEEN now()-interval '11 minutes' AND now()+interval '1 minute' THEN 'stale'
    ELSE 'fresh' END AS state
 ) obs `

func resolveRelay(ctx context.Context, db tcprelaystore.Rows, project, conn, ip string, port, limit int, target string, bridgePort int) (tcprelay.Config, error) {
	if bridgePort == 0 {
		bridgePort = 443
	}
	options, err := tcprelaystore.Targets(ctx, db, project, conn)
	if err != nil {
		return tcprelay.Config{}, errors.New("Не удалось проверить действующие входы")
	}
	for _, opt := range options {
		if opt.ID != target || opt.Port != bridgePort {
			continue
		}
		cfg := tcprelay.Config{ListenIP: ip, Port: port, TargetIP: opt.IP, ServerName: opt.Domain, Limit: limit}
		if bridgePort != 443 {
			cfg.TargetPort = bridgePort
		}
		if cfg.Valid() {
			return cfg, nil
		}
	}
	return tcprelay.Config{}, tcprelay.ErrBinding
}

func saveRelay(ctx context.Context, tx *sql.Tx, id, target string, c tcprelay.Config) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO core_tcp_relays(node_id,target_id,listen_ip,port,target_ip,server_name,max_connections,state,backend,target_port)
 VALUES($1,$2,$3,$4,$5,$6,$7,'pending',$8,$9) ON CONFLICT(node_id) DO UPDATE SET
 target_id=$2,listen_ip=$3,port=$4,target_ip=$5,server_name=$6,max_connections=$7,backend=$8,target_port=$9,state='pending',updated_at=now()`,
		id, target, c.ListenIP, c.Port, c.TargetIP, c.ServerName, c.Limit, c.Backend.Effective(), c.BridgePort())
	return err
}

func (j *setupJob) installRelay(ctx context.Context) error { return j.changeRelay(ctx, "relay-verify") }

func (j *setupJob) changeRelay(ctx context.Context, action string) error {
	// Keep the project-wide apply lock on a separate connection. The intent
	// must survive a disconnected browser or a Core restart during a systemd job.
	lifetime, cancelLock := context.WithTimeout(context.WithoutCancel(ctx), 7*time.Minute)
	defer cancelLock()
	lock, err := j.api.db.BeginTx(lifetime, nil)
	if err != nil {
		return err
	}
	defer lock.Rollback()
	var held bool
	if err = lock.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended($1,84))", j.project).Scan(&held); err != nil || !held {
		return errors.New("Дождитесь завершения операции Flow или Relay и повторите проверку")
	}
	tx, err := j.api.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var c tcprelay.Config
	var target, state string
	var ssh int
	err = tx.QueryRowContext(ctx, `SELECT r.target_id,r.listen_ip,r.port,r.target_ip,CASE WHEN r.target_port=443 THEN 0 ELSE r.target_port END,r.server_name,r.max_connections,r.backend,r.state,n.connection_id,n.ip,n.ssh_port,a.id
 FROM core_tcp_relays r JOIN nodes n ON n.id=r.node_id
 JOIN agents a ON a.node_id=n.id AND a.role='node' AND a.status='online' AND a.last_heartbeat_at>now()-interval '2 minutes'
 WHERE n.id=$1 AND n.project_id=$2 AND n.status='active' AND n.management_mode='axottle_managed' AND n.node_type='relay'
 AND n.runtime_mode='systemd_relay' AND coalesce(n.remnawave_node_id,'')='' AND ($3='' OR a.id=$3)
 ORDER BY a.last_heartbeat_at DESC LIMIT 1 FOR UPDATE OF r`, j.node, j.project, j.agent).Scan(&target, &c.ListenIP, &c.Port, &c.TargetIP, &c.TargetPort, &c.ServerName, &c.Limit, &c.Backend, &state, &j.q.Conn, &j.q.IP, &ssh, &j.agent)
	if err != nil {
		return errors.New("Для управления Relay нужен зарегистрированный агент в сети")
	}
	var busy bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM agent_tasks WHERE node_id=$1 AND kind IN ('relay.apply','relay.remove','relay.site') AND status IN ('pending','leased','running'))`, j.node).Scan(&busy)
	if err != nil || busy {
		return errors.New("Дождитесь подтверждения предыдущей операции агента")
	}
	var page, pending []byte
	var updated time.Time
	if err = tx.QueryRowContext(ctx, "SELECT site,site_pending,updated_at FROM core_tcp_relays WHERE node_id=$1", j.node).Scan(&page, &pending, &updated); err != nil {
		return err
	}
	if j.relayExpected != nil && !j.relayExpected.Equal(updated) {
		return errors.New("Другой оператор изменил настройки ретранслятора. Обновите статус и проверьте параметры")
	}
	if action == "relay-site" || action == "relay-verify" && (len(page) > 0 || len(pending) > 0) {
		if state != "verified" || c.Backend != tcprelay.Nginx || c.Port != 443 || ssh == 80 || ssh == 443 || j.q.IP != c.ListenIP {
			return errors.New("Страница требует подтверждённый Nginx Stream на 443 и свободный порт 80")
		}
		expected, e := resolveRelay(ctx, tx, j.project, j.q.Conn, j.q.IP, c.Port, c.Limit, target, c.BridgePort())
		if e != nil {
			return e
		}
		expected.Backend = c.Backend
		if c != expected {
			return tcprelay.ErrBinding
		}
		return j.changeRelaySite(ctx, tx, lock, c, page, pending, updated)
	}
	if len(page) > 0 || len(pending) > 0 {
		return errors.New("Сначала отключите локальную страницу и дождитесь подтверждения")
	}
	previous := c.Backend
	switching := action == "relay-switch"
	if switching {
		if state != "verified" && state != "pending" || j.q.RelayBackend == "" || !j.q.RelayBackend.Valid() || j.q.RelayBackend == previous {
			return errors.New("Проверьте текущую службу и обновите карточку Relay")
		}
		// Never change a destination, port, or limit underneath a published Flow.
		c.Backend = j.q.RelayBackend
	}
	removing := action == "relay-remove"
	if removing {
		if state == "disabled" {
			return nil
		}
		var used bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM connection_bundles b JOIN flow_generated_resources f ON f.bundle_id=b.id AND f.version_id=b.active_version_id
   WHERE b.project_id=$1 AND f.metadata_json->>'tcp_relay_id'=$2) OR EXISTS(SELECT FROM core_flow_apply_operations WHERE project_id=$1 AND status='reconciliation_required')`, j.project, j.node).Scan(&used)
		if err != nil || used {
			return errors.New("Сначала переведите связанные Flow на другой вход и примените изменения")
		}
	} else {
		if state == "removing" {
			return errors.New("Завершите отключение Relay")
		}
		if state != "disabled" {
			j.q.RelayTargetPort = c.BridgePort()
			j.q.NodePort, j.q.RelayLimit, j.q.RelayTarget = c.Port, c.Limit, target
		}
		if ssh == j.q.NodePort {
			return errors.New("Порт занят SSH")
		}
		next, e := resolveRelay(ctx, tx, j.project, j.q.Conn, j.q.IP, j.q.NodePort, j.q.RelayLimit, j.q.RelayTarget, j.q.RelayTargetPort)
		if e != nil {
			return e
		}
		next.Backend = c.Backend
		if state != "disabled" && c != next {
			return tcprelay.ErrBinding
		}
		if switching {
			if _, err = tx.ExecContext(ctx, "UPDATE core_tcp_relays SET backend=$2,state='pending',updated_at=now() WHERE node_id=$1", j.node, c.Backend); err != nil {
				return err
			}
		}
		if state == "disabled" {
			if j.q.RelayBackend != "" {
				next.Backend = j.q.RelayBackend
			}
			c = next
			if err = saveRelay(ctx, tx, j.node, j.q.RelayTarget, c); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE nodes SET node_port=$2,updated_at=now() WHERE id=$1`, j.node, c.Port); err != nil {
				return err
			}
		}
	}
	// Commit the intent before waiting for the agent. Lost confirmations can
	// only retry the same pair. A pending removal cannot enter a new Flow.
	if removing {
		if _, err = tx.ExecContext(ctx, `UPDATE core_tcp_relays SET state='removing',updated_at=now() WHERE node_id=$1`, j.node); err != nil {
			return err
		}
	}
	// Hold the project lock while the agent performs the change.
	if err = tx.Commit(); err != nil {
		return err
	}
	kind, final, flag := "relay.apply", "verified", "verified"
	if removing {
		kind, final, flag = "relay.remove", "disabled", "removed"
	}
	// Keep the lock and finish verification even if the browser disconnects.
	run, stop := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Minute)
	defer stop()
	perform := func(cfg tcprelay.Config, task, expect string) error {
		payload := map[string]any{"listen_ip": cfg.ListenIP, "port": cfg.Port, "target_ip": cfg.TargetIP, "server_name": cfg.ServerName, "limit": cfg.Limit}
		if cfg.TargetPort != 0 {
			payload["target_port"] = cfg.TargetPort
		}
		// Older agents reject unknown fields on their strict task decoder.
		if cfg.Backend == tcprelay.Nginx {
			payload["backend"] = string(cfg.Backend)
		}
		result, e := j.task(run, task, payload, "")
		if e != nil {
			return e
		}
		backend, _ := result["backend"].(string)
		if result[expect] != true || tcprelay.Backend(backend).Effective() != cfg.Backend.Effective() {
			return errors.New("Агент не подтвердил выбранную службу Relay. Проверьте версию агента")
		}
		if expect == "verified" {
			return j.api.install.verifyRelay(run, cfg)
		}
		return nil
	}
	outcome := perform(c, kind, flag)
	if outcome != nil {
		if !switching {
			return outcome
		}
		// After a lost reply the agent may already have rolled back. An unfinished
		// change must not race a second task or be labelled verified.
		if e := lock.QueryRowContext(run, `SELECT EXISTS(SELECT FROM agent_tasks WHERE node_id=$1 AND kind='relay.apply' AND status IN ('pending','leased','running'))`, j.node).Scan(&busy); e != nil || busy {
			return outcome
		}
		c.Backend = previous
		if e := perform(c, "relay.inspect", "verified"); e != nil {
			if e = perform(c, "relay.apply", "verified"); e != nil {
				return errors.Join(outcome, errors.New("Не удалось подтвердить восстановление прежней службы. Повторите проверку"), e)
			}
		}
		outcome = errors.Join(outcome, errors.New("Прежняя служба восстановлена и проверена"))
	}
	if _, err = lock.ExecContext(run, `UPDATE core_tcp_relays SET state=$2,backend=$3,updated_at=now() WHERE node_id=$1`, j.node, final, c.Backend); err != nil {
		return err
	}
	if err = lock.Commit(); err != nil {
		return err
	}
	return outcome
}

func (a *APIPlane) handleRelay(w http.ResponseWriter, r *http.Request, op *Operator, pid, action string) {
	var q struct {
		Expected   *time.Time        `json:"expected_updated_at"`
		Page       *relaySiteRequest `json:"page"`
		ID         string            `json:"node_id"`
		Conn       string            `json:"connection_id"`
		TargetPort int               `json:"target_port"`
		Target     string            `json:"target_id"`
		Port       int               `json:"port"`
		Limit      int               `json:"limit"`
		Backend    tcprelay.Backend  `json:"backend"`
	}
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	if decodeJSONLimit(r, &q, 2048) != nil || !q.Backend.Valid() {
		fail(400, "Проверьте параметры Relay")
		return
	}
	ctx := r.Context()
	if action == "relay-targets" && agentIDPattern.MatchString(q.Conn) {
		items, err := tcprelaystore.Targets(ctx, a.db, pid, q.Conn)
		if err != nil {
			storageFailure(w)
			return
		}
		writeJSON(w, 200, map[string]any{"targets": items})
		return
	}
	if !agentIDPattern.MatchString(q.ID) || !op.Can("nodes.edit") {
		fail(403, "Нужны права на изменение ноды")
		return
	}
	if action == "relay-status" {
		var item struct {
			ClientAddress string   `json:"client_address,omitempty"`
			Domains       []string `json:"domains"`
			CanSite       bool     `json:"can_site"`
			Pending       bool     `json:"site_pending"`
			SiteHealthy   *bool    `json:"site_healthy,omitempty"`
			Target        string   `json:"target_id"`
			Conn          string   `json:"connection_id"`
			State         string   `json:"state"`
			tcprelay.Config
			Updated     time.Time  `json:"updated_at"`
			Checked     *time.Time `json:"checked_at,omitempty"`
			Observation string     `json:"observation"`
			LastSuccess *time.Time `json:"last_success_at,omitempty"`
			ValidFor    int        `json:"valid_for_seconds"`
			Healthy     *bool      `json:"healthy,omitempty"`
		}
		var primary string
		var page []byte
		err := a.db.QueryRowContext(ctx, `SELECT coalesce(n.domain,''),r.site,r.site_pending IS NOT NULL,CASE WHEN obs.state='fresh' AND w.status='succeeded' THEN w.result_json->'site_ok'='true'::jsonb END,r.target_id,n.connection_id,r.state,r.listen_ip,r.port,r.target_ip,CASE WHEN r.target_port=443 THEN 0 ELSE r.target_port END,r.server_name,r.max_connections,r.backend,r.updated_at,
  w.finished_at,CASE WHEN obs.state='fresh' THEN w.status='succeeded' AND coalesce(w.result_json->>'verified','false')='true' END,
 obs.state,w.last_success,CASE WHEN obs.state='fresh' THEN greatest(0,floor(extract(epoch from (least(w.finished_at+interval '11 minutes',a.last_heartbeat_at+interval '2 minutes')-now()))))::int ELSE 0 END
 FROM core_tcp_relays r JOIN nodes n ON n.id=r.node_id
 LEFT JOIN agents a ON a.node_id=n.id AND a.role='node' `+relayObservation+`
  WHERE n.project_id=$1 AND n.id=$2 AND n.node_type='relay' AND n.status='active'`, pid, q.ID).Scan(&primary, &page, &item.Pending, &item.SiteHealthy, &item.Target, &item.Conn, &item.State, &item.ListenIP, &item.Port, &item.TargetIP, &item.TargetPort, &item.ServerName, &item.Limit, &item.Backend, &item.Updated, &item.Checked, &item.Healthy, &item.Observation, &item.LastSuccess, &item.ValidFor)
		if errors.Is(err, sql.ErrNoRows) {
			fail(404, "Ретранслятор не найден")
			return
		}
		if err != nil || len(page) > 0 && json.Unmarshal(page, &item.Site) != nil {
			storageFailure(w)
			return
		}
		var site string
		if item.Site != nil {
			site = item.Site.Domain
		}
		item.ClientAddress = tcprelay.ClientDomain(primary, site)
		item.CanSite = op.Can("selfsteal.manage") && item.Backend == tcprelay.Nginx && item.Port == 443 && item.State == "verified"
		if item.CanSite {
			item.Domains, err = relayDomains(ctx, a.db, q.ID, item.ServerName)
			if err != nil {
				storageFailure(w)
				return
			}
		}
		writeJSON(w, 200, item)
		return
	}
	if a.install == nil || a.agents == nil {
		fail(503, "Служба установки недоступна")
		return
	}
	if action == "relay-site" && (!op.Can("selfsteal.manage") || q.Page == nil) {
		fail(403, "Нужны настройки страницы и права управления SelfSteal")
		return
	}
	if action != "relay-site" && action != "relay-verify" && action != "relay-remove" && action != "relay-switch" {
		fail(400, "Неизвестная операция")
		return
	}
	job := setupJob{relayExpected: q.Expected, api: a, project: pid, node: q.ID, op: op, q: setupRequest{RelayBackend: q.Backend, NodePort: q.Port, RelayLimit: q.Limit, RelayTarget: q.Target, RelayTargetPort: q.TargetPort}}
	if action == "relay-site" {
		job.relayPage = q.Page
	}
	e := job.changeRelay(ctx, action)
	a.recordAudit(ctx, op, action, "node", q.ID, "", "Управление TCP-ретранслятором", e == nil)
	if e != nil {
		fail(409, e.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
