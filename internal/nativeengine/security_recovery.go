package nativeengine

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// A reason belongs to a single read-only security.check, and survives a
// restart. A failed retry cannot schedule another retry of its own.
const (
	securityReadReason   = "panel_security"
	securityRetryReason  = "panel_security_retry"
	securityManualReason = "panel_security_manual"
	securityManualRetry  = "panel_security_manual_retry"
	securityTimeout      = 5 * time.Minute
)

func (n *securityNode) retryStatus() string {
	if (n.checkReason != securityRetryReason && n.checkReason != securityManualRetry) || n.check.agent.String != n.agent {
		return ""
	}
	switch n.Check {
	case "pending":
		return "queued"
	case "failed", "invalid", "timeout":
		return "exhausted"
	}
	return ""
}

// Manual requests have their usual one-minute cooldown. A schedule allows
// one extra read between regular checks, never a service or firewall change.
func (n *securityNode) retryDue(now time.Time) bool {
	if (n.checkReason != securityReadReason && n.checkReason != securityManualReason) || n.check.agent.String != n.agent {
		return false
	}
	switch n.Check {
	case "timeout":
		return true
	case "failed", "invalid":
		return n.checkUpdated.Valid && now.Sub(n.checkUpdated.Time) >= time.Minute
	}
	return false
}

// The project lock serializes scheduler ticks and operator requests. Lock
// the node before its tasks, like incoming results and agent mode changes.
func queueSecurityRead(ctx context.Context, tx *sql.Tx, project, actor string, n *securityNode, kind string, payload []byte, gap time.Duration, automatic bool) (bool, error) {
	previous, state, capability := n.check, n.Check, "can_security_check"
	if kind == "egress_guard.status" {
		previous, state, capability = n.guard, n.Egress, "can_apply_firewall"
	} else if kind != "security.check" {
		return false, errors.New("unsupported diagnostic")
	}
	now := time.Now()
	due := previous.agent.String != n.agent || !previous.created.Valid || now.Sub(previous.created.Time) >= gap
	retry := automatic && !due && kind == "security.check" && n.retryDue(now)
	if !due && !retry && state != "timeout" {
		return false, nil
	}

	var enrolled time.Time
	err := tx.QueryRowContext(ctx, `SELECT a.enrolled_at FROM nodes n JOIN agents a ON a.node_id=n.id
 WHERE n.id=$1 AND n.project_id=$2 AND n.status='active' AND n.management_mode='axottle_managed'
 AND a.id=$3 AND a.role='node' AND a.status='online'
 AND a.last_heartbeat_at BETWEEN now()-interval '120 seconds' AND now()+interval '30 seconds'
 AND a.capabilities_json->>$4='true' FOR UPDATE OF n`, n.ID, project, n.agent, capability).Scan(&enrolled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	// A new registration may reuse the ID while we wait for the node lock.
	if retry && (!previous.created.Valid || previous.created.Time.Before(enrolled)) {
		return false, nil
	}
	// A due read can encounter an old pending check from before enrollment,
	// even when the current snapshot has no previous check.
	// A lease that is still live takes precedence over the UI's age limit.
	// Only expire reads. An egress_guard.apply is never retried or terminated.
	if state == "timeout" || due {
		res, err := tx.ExecContext(ctx, `UPDATE agent_tasks SET status='failed',finished_at=clock_timestamp(),
   updated_at=clock_timestamp(),lease_expires_at=NULL,error_message='Истёк срок ожидания ответа на проверку.'
   WHERE node_id=$1 AND agent_id=$2 AND kind=$3 AND finished_at IS NULL
   AND ((kind='security.check' AND payload_json->>'reason' IN ('panel_security','panel_security_retry','panel_security_verify','panel_security_manual','panel_security_manual_retry'))
        OR kind='egress_guard.status')
   AND status IN ('pending','leased','running') AND created_at<=now()-interval '5 minutes'
   AND (lease_expires_at IS NULL OR lease_expires_at<=now())
   AND (status='pending' OR lease_expires_at IS NOT NULL OR greatest(updated_at,started_at,leased_at)<=now()-interval '5 minutes')`,
			n.ID, n.agent, kind)
		if err != nil {
			return false, err
		}
		count, err := res.RowsAffected()
		if err != nil {
			return false, err
		}
		// A concurrent reply has priority over a decision made on an older snapshot.
		if state == "timeout" && count == 0 {
			return false, nil
		}
	}
	if !due && !retry {
		return false, nil
	}
	if retry {
		payload = []byte(`{"reason":"panel_security_retry"}`)
		if n.checkReason == securityManualReason {
			payload = []byte(`{"reason":"panel_security_manual_retry"}`)
		}
	}
	id := "tk_" + randomHex(12)
	if err = validateTaskSize(id, kind, payload); err != nil {
		return false, err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO agent_tasks(id,node_id,agent_id,kind,payload_json,created_by)
 SELECT $1,$2,$3,$4,$5::jsonb,$6 WHERE NOT EXISTS(
  SELECT FROM agent_tasks WHERE node_id=$2 AND (kind=$4 OR ($4='egress_guard.status' AND kind='egress_guard.apply'))
  AND status IN ('pending','leased','running'))
 AND (NOT $7::boolean OR EXISTS(
  SELECT FROM agent_tasks WHERE id=$8 AND node_id=$2 AND agent_id=$3 AND kind='security.check'
  AND payload_json->>'reason'=$10 AND status=$9))`, id, n.ID, n.agent, kind, payload, actor, retry, n.checkID,
		retrySourceStatus(n), n.checkReason)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil || count == 0 {
		return false, err
	}
	if retry {
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,status,metadata_json)
   VALUES('system',$1,'security.check.retried','node',$2,'ok',jsonb_build_object(
   'project_id',$3::text,'previous_task',$4::text,'task_id',$5::text,'reason',$6::text))`, actor, n.ID, project, n.checkID, id, state)
	}
	return true, err
}

func retrySourceStatus(n *securityNode) string {
	if n.Check == "timeout" {
		return "failed"
	}
	return n.check.status.String
}
