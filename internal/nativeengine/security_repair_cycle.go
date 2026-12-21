package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Called under the same per-project advisory lock as schedule writes.
// Recovery has its own one-shot job, never a side effect of a check.
func advanceRepair(ctx context.Context, tx *sql.Tx, n *securityNode) (handled, queued bool, err error) {
	p := n.repair
	now := time.Now().UTC()
	unit := n.unitState(p.Service, now)
	switch p.State {
	case "armed", "recovered":
		if unit == "" || unit == "healthy" || unit == "unknown" {
			return false, false, nil
		}
	case "queued", "verifying":
	default:
		return false, false, nil
	}
	// Refresh all bindings after waiting for the node. Mode changes and
	// re-enrollment must not allow the old grant to be written back.
	err = tx.QueryRowContext(ctx, `SELECT `+nodeOnline+`,
 coalesce(a.capabilities_json->'can_security_check'='true'::jsonb,false),
 coalesce(n.node_type<>'bot_runner' AND a.capabilities_json->'can_recover_security_service'='true'::jsonb,false)
 FROM nodes n JOIN agents a ON a.node_id=n.id AND a.role='node'
 JOIN system_settings s ON s.key=$5 AND s.value_json->>'revision'=$6
 WHERE n.id=$1 AND n.project_id=$2 AND n.status='active' AND n.management_mode='axottle_managed'
 AND a.id=$3 AND a.enrolled_at=$4 FOR UPDATE OF n`, n.ID, p.Project, p.Agent, n.enrollment.Time, repairPrefix+n.ID, p.Revision).
		Scan(&n.Online, &n.capable, &n.repairCapable)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	block := func(reason string) (bool, bool, error) {
		return false, false, saveRepair(ctx, tx, n.ID, p, "blocked", reason)
	}
	authorized, err := repairOwner(ctx, tx, p.Owner)
	if err != nil {
		return false, false, err
	}
	if !authorized {
		return block("revoked")
	}
	now = time.Now().UTC()
	switch p.State {
	case "verifying":
		waiting, healthy, err := verifyRepair(ctx, tx, n)
		if err != nil || waiting {
			return waiting, false, err
		}
		if p.Reason != "" {
			return block(p.Reason)
		}
		if healthy {
			return false, false, saveRepair(ctx, tx, n.ID, p, "recovered", "")
		}
		return block("unconfirmed")
	case "queued":
		var status string
		err = tx.QueryRowContext(ctx, `SELECT status FROM agent_tasks WHERE id=$1 AND node_id=$2 AND agent_id=$3 AND kind=$4 FOR UPDATE`, p.Task, n.ID, p.Agent, repairKind).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			return block("unconfirmed")
		}
		if err != nil {
			return false, false, err
		}
		if status == "pending" || status == "leased" || status == "running" {
			if now.Sub(p.LastAttempt) < repairLifetime+30*time.Second {
				return true, false, nil
			}
			_, err = tx.ExecContext(ctx, `UPDATE agent_tasks SET status='failed',finished_at=clock_timestamp(),updated_at=clock_timestamp(),
    lease_expires_at=NULL,error_message='Истёк срок восстановления службы. Повторный запуск запрещён.' WHERE id=$1`, p.Task)
			if err != nil {
				return false, false, err
			}
			status = "failed"
		}
		if status == "canceled" || !n.Online || !n.capable || !n.repairCapable || now.Sub(p.Changed) >= securityTimeout {
			return block("unconfirmed")
		}
		if status != "succeeded" {
			p.Reason = "failed"
		}
		// A command acknowledgement alone can never clear the warning.
		p.Verify = "tk_" + randomHex(12)
		result, err := tx.ExecContext(ctx, `INSERT INTO agent_tasks(id,node_id,agent_id,kind,payload_json,created_by)
   SELECT $1,$2,$3,'security.check','{"reason":"panel_security_verify"}','axottle-security'
   WHERE NOT EXISTS(SELECT FROM agent_tasks WHERE node_id=$2 AND kind='security.check' AND status IN ('pending','leased','running'))`, p.Verify, n.ID, p.Agent)
		if err != nil {
			return false, false, err
		}
		if !oneSetupRow(result) {
			p.Verify = ""
			return false, false, nil
		}
		return true, true, saveRepair(ctx, tx, n.ID, p, "verifying", p.Reason)
	}
	unit = n.unitState(p.Service, now)
	if unit == "" {
		return false, false, nil
	}
	if unit == "stopped" {
		return block("stopped")
	}
	if unit != "failed" {
		return block(unit)
	}
	if now.Sub(p.LastAttempt) < repairCooldown {
		return block("cooldown")
	}
	if n.checkReason != securityReadReason && n.checkReason != securityRetryReason {
		return false, false, nil
	}
	if n.check.created.Time.Before(p.Changed) {
		return false, false, nil
	}
	p.Task = "tk_" + randomHex(12)
	p.Verify = ""
	p.LastAttempt = now
	body, _ := json.Marshal(map[string]any{"service": p.Service, "confirmed": true, "expires_at": now.Add(repairLifetime).Unix(), "axottle_expected_agent_id": p.Agent})
	// A manual check and its retry have distinct reasons. Also check the issuer.
	// Only the scheduler's own evidence from this schedule can trigger a start.
	result, err := tx.ExecContext(ctx, `INSERT INTO agent_tasks(id,node_id,agent_id,kind,payload_json,created_by)
 SELECT $1,$2,$3,$4,$5::jsonb,'axottle-security'
 WHERE $6=(SELECT id FROM agent_tasks WHERE node_id=$2 AND kind='security.check' AND status<>'canceled' ORDER BY created_at DESC,id DESC LIMIT 1)
 AND EXISTS (SELECT FROM agent_tasks c JOIN system_settings s ON s.key=$7
   WHERE c.id=$6 AND c.agent_id=$3 AND c.created_by='axottle-security' AND c.created_at>=s.updated_at)
 AND NOT EXISTS (SELECT FROM agent_tasks WHERE node_id=$2 AND status IN ('pending','leased','running')
 AND kind IN ('security.recover','systemd.action','security.apply','security_services.install','fail2ban.service_action','crowdsec.service_action'))`,
		p.Task, n.ID, p.Agent, repairKind, body, n.checkID, securityPrefix+p.Project)
	if err != nil || !oneSetupRow(result) {
		return false, false, err
	}
	return true, true, saveRepair(ctx, tx, n.ID, p, "queued", "")
}

// A manual check from the node card may have displaced the verification
// in the inventory. Only the monitor's own check can confirm the recovery.
func verifyRepair(ctx context.Context, tx *sql.Tx, n *securityNode) (waiting, healthy bool, err error) {
	p := n.repair
	report := securityNode{agent: n.agent, enrollment: n.enrollment, Online: n.Online,
		capable: n.capable, repairCapable: n.repairCapable}
	c := &report.check
	err = tx.QueryRowContext(ctx, `SELECT status,created_at,finished_at,result_json,agent_id,updated_at
 FROM agent_tasks WHERE id=$1 AND node_id=$2 AND agent_id=$3 AND created_at>=$4
 AND kind='security.check' AND created_by='axottle-security' AND payload_json->>'reason'='panel_security_verify'
 FOR UPDATE`, p.Verify, n.ID, p.Agent, n.enrollment.Time).
		Scan(&c.status, &c.created, &c.finished, &c.result, &c.agent, &report.checkUpdated)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	now := time.Now().UTC()
	state := c.state(p.Agent, now, securityTimeout)
	if state == "pending" || state == "timeout" {
		if state == "pending" && now.Sub(p.Changed) < securityTimeout {
			return true, false, nil
		}
		// Expire only this read, even when the schedule is paused. Respect a
		// live lease or a recent update, as in queueSecurityRead.
		_, err = tx.ExecContext(ctx, `UPDATE agent_tasks SET status='failed',finished_at=clock_timestamp(),
 updated_at=clock_timestamp(),lease_expires_at=NULL,error_message='Истёк срок ожидания ответа на проверку.'
 WHERE id=$1 AND finished_at IS NULL AND (lease_expires_at IS NULL OR lease_expires_at<=clock_timestamp())
 AND (status='pending' OR lease_expires_at IS NOT NULL OR greatest(updated_at,started_at,leased_at)<=clock_timestamp()-interval '5 minutes')`, p.Verify)
		return false, false, err
	}
	if state != "received" || p.Reason != "" || now.Sub(p.Changed) >= securityTimeout {
		return false, false, nil
	}
	report.evaluate(now, securityTimeout)
	if report.unitState(p.Service, now) != "healthy" {
		return false, false, nil
	}
	// Require both the original acknowledgement and the independent report.
	// A later failure supersedes it, even behind another pending check.
	var confirmed bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM agent_tasks
 WHERE id=$7 AND node_id=$1 AND agent_id=$2 AND kind='security.recover' AND status='succeeded'
 AND created_by='axottle-security' AND created_at>=$4 AND payload_json->>'service'=$6)
 AND NOT EXISTS (SELECT FROM agent_tasks
 WHERE node_id=$1 AND agent_id=$2 AND kind='security.check' AND status='succeeded'
 AND id<>$3 AND created_at>=$4 AND finished_at>=created_at AND finished_at>=$5
 AND (result_json->'ids'->>($6::text||'_unit') IN ('failed','stopped','disabled','absent','forbidden')
 OR result_json->'ids'->($6::text||'_active')='false'::jsonb
 OR result_json->'ids'->($6::text||'_present')='false'::jsonb))`,
		n.ID, p.Agent, p.Verify, n.enrollment.Time, c.finished.Time, p.Service, p.Task).Scan(&confirmed)
	return false, confirmed, err
}

// Revalidate just before delivery. The consumer already holds the task
// and a share lock on its node. Never re-lease a service change.
func allowRepairLease(ctx context.Context, tx *sql.Tx, ident AgentIdentity, id string) (bool, error) {
	if ident.Role != "node" || ident.NodeID == "" {
		return false, nil
	}
	var owner string
	err := tx.QueryRowContext(ctx, `SELECT p.value_json->>'owner' FROM agent_tasks t JOIN nodes n ON n.id=t.node_id
 JOIN agents a ON a.node_id=n.id AND a.id=t.agent_id AND a.role='node'
 JOIN system_settings p ON p.key=$4||n.id
 JOIN system_settings s ON s.key=$5||n.project_id
 WHERE t.id=$1 AND t.node_id=$2 AND t.agent_id=$3 AND t.kind='security.recover' AND t.created_by='axottle-security'
 AND t.status='pending' AND t.created_at>=a.enrolled_at
 AND n.status='active' AND n.node_type<>'bot_runner' AND n.management_mode='axottle_managed'
 AND a.status='online' AND a.capabilities_json->'can_security_check'='true'::jsonb AND a.capabilities_json->'can_recover_security_service'='true'::jsonb
 AND a.last_heartbeat_at BETWEEN clock_timestamp()-interval '120 seconds' AND clock_timestamp()+interval '30 seconds'
 AND s.value_json->>'minutes' IN ('15','30','60','180','360') AND t.created_at>=s.updated_at
 AND p.value_json->>'project'=n.project_id AND p.value_json->>'agent'=a.id
 AND p.value_json->>'enrollment'=((extract(epoch from a.enrolled_at)*1000000)::bigint)::text
 AND p.value_json->>'task'=t.id AND p.value_json->>'state'='queued'
 AND p.value_json->>'service'=t.payload_json->>'service'
 AND t.payload_json->>'axottle_expected_agent_id'=a.id
 AND t.created_at>clock_timestamp()-interval '90 seconds'
 AND t.created_at<=clock_timestamp()
 AND t.payload_json->>'service' IN ('fail2ban','crowdsec')
 AND t.payload_json->'confirmed'='true'::jsonb
 AND (t.payload_json->'expires_at') > to_jsonb(floor(extract(epoch from clock_timestamp())))
 AND (t.payload_json->'expires_at') <= to_jsonb(floor(extract(epoch from clock_timestamp()))+120)
 FOR SHARE OF p`, id, ident.NodeID, ident.ID, repairPrefix, securityPrefix).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return repairOwner(ctx, tx, owner)
}

func repairOwner(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT permissions FROM admins WHERE id=$1 AND is_bootstrap_superuser AND status='active' FOR SHARE`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	op := Operator{IsBootstrapSuperuser: true}
	if err = json.Unmarshal(raw, &op.Permissions); err != nil {
		return false, err
	}
	return canCheckSecurity(&op), nil
}
