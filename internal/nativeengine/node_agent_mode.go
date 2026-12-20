package nativeengine

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
)

const agentlessTaskReason = "Задача отменена. Для ноды выбран режим «Без агента»."

func validNodeAgentMode(mode string) bool {
	return mode == "axottle_managed" || mode == "agentless"
}

func canChangeAgentMode(op *Operator) bool {
	return op.Can("nodes.view") && op.Can("nodes.edit") && op.Can("nodes.operate")
}

// Authentication can precede a mode change, especially if a report takes
// time to upload. Hold the node until all effects of this report commit.
func lockAgentReport(w http.ResponseWriter, ctx context.Context, tx *sql.Tx, nodeID string, recordContact bool) bool {
	if nodeID == "" { // A connection agent may have no node.
		return true
	}
	query := `SELECT id FROM nodes WHERE id=$1 AND status<>'removed'
		AND management_mode<>'agentless' FOR SHARE`
	if recordContact {
		// Services and task results carry agent-supplied sample times. Record
		// receipt independently of those times and of heartbeat and metrics.
		query = `UPDATE nodes SET last_seen_at=clock_timestamp() WHERE id=$1 AND status<>'removed'
			AND management_mode<>'agentless' RETURNING id`
	}
	var id string
	err := tx.QueryRowContext(ctx, query, nodeID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusGone, map[string]string{"error": "node no longer accepts agent reports"})
		return false
	}
	if err != nil {
		storageFailure(w)
		return false
	}
	return true
}

func (a *APIPlane) handleNodeAgentMode(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	if !canChangeAgentMode(op) {
		fail(http.StatusForbidden, "Недостаточно прав для смены режима ноды.")
		return
	}
	ctx := r.Context()
	project, code := a.verifyNodeAccess(ctx, op, r, nodeID)
	if code != http.StatusOK {
		fail(code, "Нода недоступна.")
		return
	}
	if project == "" {
		fail(http.StatusForbidden, "Смена режима доступна только для ноды в проекте.")
		return
	}
	var body map[string]string
	if decodeJSONLimit(r, &body, 4096) != nil || len(body) != 1 || !validNodeAgentMode(body["management_mode"]) {
		fail(http.StatusBadRequest, "Укажите режим axottle_managed или agentless.")
		return
	}
	target := body["management_mode"]
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()

	var name, status, current string
	err = tx.QueryRowContext(ctx, `SELECT name,status,management_mode FROM nodes
		WHERE id=$1 AND project_id=$2 AND status<>'removed' FOR UPDATE`, nodeID, project).Scan(&name, &status, &current)
	if errors.Is(err, sql.ErrNoRows) {
		fail(http.StatusNotFound, "Нода недоступна.")
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	// Uploading the request and waiting for the node lock can outlive
	// the operator's grants. Check again before even an idempotent reply.
	lockedOp, _, authorized := a.authenticateOperator(r, tx)
	if !authorized || lockedOp.ID != op.ID || !canChangeAgentMode(lockedOp) || !lockedOp.allowsResource(r, project) {
		fail(http.StatusForbidden, "Недостаточно прав для смены режима ноды.")
		return
	}
	if status != "active" || !validNodeAgentMode(current) {
		fail(http.StatusConflict, "Сменить режим можно только у активной ноды под управлением Axottle или в режиме «Без агента».")
		return
	}
	// A repeated request after a lost response must not change the queue
	// or record a second transition.
	response := map[string]any{"ok": true, "management_mode": target}
	if current == target {
		writeJSON(w, http.StatusOK, response)
		return
	}

	// Read these after acquiring the lock. A lease, enrollment or heartbeat
	// that committed while we waited must be visible to this statement.
	var installing, busy, live bool
	err = tx.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT FROM node_install_recipes WHERE node_id=$1 AND status='running'),
		EXISTS (SELECT FROM agent_tasks WHERE node_id=$1 AND finished_at IS NULL
			AND (status='running' OR (status='leased' AND (lease_expires_at IS NULL OR lease_expires_at>now())))),
		EXISTS (SELECT FROM agents a JOIN nodes n ON n.id=a.node_id WHERE n.id=$1
			AND greatest(a.last_heartbeat_at,a.last_metrics_at,n.last_seen_at)>=statement_timestamp()-interval '3 minutes')`, nodeID).Scan(&installing, &busy, &live)
	switch {
	case err != nil:
		storageFailure(w)
		return
	case installing:
		fail(http.StatusConflict, "Дождитесь завершения установки на ноде.")
		return
	case busy:
		fail(http.StatusConflict, "Дождитесь завершения задачи агента.")
		return
	case live:
		fail(http.StatusConflict, "Агент недавно выходил на связь. Повторите попытку через три минуты после последнего отчёта.")
		return
	}

	summary := "Восстановлен режим с агентом."
	if target == "agentless" {
		summary = "Для ноды выбран режим «Без агента»."
	}
	// Also discard work queued by a legacy producer while the node was
	// agentless. Returning to managed mode must not dispatch stale commands.
	canceled, err := cancelAgentlessTasks(ctx, tx, nodeID)
	if err != nil {
		storageFailure(w)
		return
	}
	if target == "agentless" {
		if _, err := tx.ExecContext(ctx, "DELETE FROM system_settings WHERE key=$1", repairPrefix+nodeID); err != nil {
			storageFailure(w)
			return
		}
		// The separate diagnostics table is created on first use.
		var regions bool
		if err := tx.QueryRowContext(ctx, "SELECT to_regclass('node_egress_region_checks') IS NOT NULL").Scan(&regions); err != nil {
			storageFailure(w)
			return
		}
		if regions {
			if _, err := tx.ExecContext(ctx, `UPDATE node_egress_region_checks
 SET state='canceled',finished_at=now(),updated_at=now()
 WHERE node_id=$1 AND project_id=$2 AND state='pending'`, nodeID, project); err != nil {
				storageFailure(w)
				return
			}
		}
	}
	changed, err := tx.ExecContext(ctx, `UPDATE nodes SET management_mode=$3,updated_at=now()
		WHERE id=$1 AND project_id=$2`, nodeID, project, target)
	if err != nil || !oneSetupRow(changed) {
		storageFailure(w)
		return
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_log
		(actor_type,actor_id,action,resource_type,resource_id,resource_name,summary,status,metadata_json)
		VALUES ('admin',$1,'node.agent_mode','node',$2,$3,$4,'ok',jsonb_build_object(
			'project_id',$5::text,'from',$6::text,'to',$7::text,'canceled_tasks',$8::int))`,
		lockedOp.Username, nodeID, name, summary, project, current, target, len(canceled))
	if err != nil || tx.Commit() != nil {
		storageFailure(w)
		return
	}
	if target == "agentless" {
		a.regionMu.Lock()
		for agent, job := range a.pendingRegions {
			if job != nil && job.NodeID == nodeID {
				delete(a.pendingRegions, agent)
				delete(a.regionLastPoll, agent)
			}
		}
		a.regionMu.Unlock()
	}
	if p := a.agents; p != nil {
		p.mu.Lock()
		for key, ident := range p.authCache {
			if ident.NodeID == nodeID {
				delete(p.authCache, key)
			}
		}
		p.mu.Unlock()
		for _, id := range canceled {
			p.notifyTaskDone(id)
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func cancelAgentlessTasks(ctx context.Context, tx *sql.Tx, nodeID string) ([]string, error) {
	// Expired leases are eligible for another poll just like pending work.
	rows, err := tx.QueryContext(ctx, `UPDATE agent_tasks SET status='canceled',finished_at=now(),
		updated_at=now(),lease_expires_at=NULL,error_message=$2
		WHERE node_id=$1 AND finished_at IS NULL
			AND (status='pending' OR (status='leased' AND lease_expires_at<=now()))
		RETURNING id,kind`, nodeID, agentlessTaskReason)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids, installs []string
	for rows.Next() {
		var id, kind string
		if err := rows.Scan(&id, &kind); err != nil {
			return nil, err
		}
		ids = append(ids, id)
		if kind == "decoy.install" {
			installs = append(installs, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(installs) > 0 {
		// Canceled tasks cannot reach finishSite. Close only the matching
		// request and leave any previously deployed version in place.
		_, err = tx.ExecContext(ctx, `UPDATE decoy_site_deployments SET
			deploy_status=CASE WHEN coalesce(metadata_json->>'active_version','')<>'' OR last_deployed_at IS NOT NULL
				THEN 'deployed' ELSE 'failed' END,
			metadata_json=(metadata_json-'requested_template_id') || '{"last_task_status":"canceled"}'::jsonb,
			updated_at=now()
			WHERE node_id=$1 AND deploy_status='installing' AND metadata_json->>'last_task_id'=ANY($2::text[])`,
			nodeID, installs)
	}
	return ids, err
}
