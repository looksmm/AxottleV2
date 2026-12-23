package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/flowstore"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

// handleRealHealthAndFlows serves real Postgres-backed health actions (list/get/
// dismiss/execute), health recheck, destination failure windows, per-unit
// diagnostics/timeline/bscheck-reports, connection-unit generated components,
// discard-draft & version rollback, and live Remnawave sync.
func (a *APIPlane) handleRealHealthAndFlows(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path

	switch {
	// --- Health Actions (real 23 rows in health_actions) ---
	case r.Method == http.MethodGet && p == "/api/v1/health/actions":
		a.handleListHealthActions(w, r)
		return true
	case strings.HasPrefix(p, "/api/v1/health/actions/"):
		rest := strings.TrimPrefix(p, "/api/v1/health/actions/")
		parts := strings.Split(rest, "/")
		if len(parts) >= 1 && agentIDPattern.MatchString(parts[0]) {
			actID := parts[0]
			if len(parts) == 1 && r.Method == http.MethodGet {
				a.handleGetHealthAction(w, r, actID)
				return true
			}
			if len(parts) == 2 && r.Method == http.MethodPost {
				switch parts[1] {
				case "dismiss":
					a.handleDismissHealthAction(w, r, actID)
					return true
				case "execute":
					a.handleExecuteHealthAction(w, r, actID)
					return true
				}
			}
		}

	// --- Health Recheck ---
	case r.Method == http.MethodPost && p == "/api/v1/health/recheck":
		a.handleHealthRecheck(w, r)
		return true

	// --- Destination Failures (real 233 rows in flow_destination_failure_windows) ---
	case r.Method == http.MethodGet && p == "/api/v1/health/destination-failures":
		a.handleRealDestinationFailures(w, r, "")
		return true

	// --- Per-unit Health sub-views ---
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/api/v1/health/connection-units/"):
		rest := strings.TrimPrefix(p, "/api/v1/health/connection-units/")
		parts := strings.Split(rest, "/")
		if len(parts) == 2 && agentIDPattern.MatchString(parts[0]) {
			unitID := parts[0]
			switch parts[1] {
			case "destination-failures":
				a.handleRealDestinationFailures(w, r, unitID)
				return true
			case "diagnostics":
				a.handleUnitDiagnostics(w, r, unitID)
				return true
			case "timeline":
				a.handleUnitTimeline(w, r, unitID)
				return true
			case "bscheck-reports":
				a.handleUnitBSCheckReports(w, r, unitID)
				return true
			}
		}

	// --- Connection-Unit components, discard-draft, rollback ---
	case strings.HasPrefix(p, "/api/v1/connection-units/"):
		rest := strings.TrimPrefix(p, "/api/v1/connection-units/")
		parts := strings.Split(rest, "/")
		if len(parts) == 2 && agentIDPattern.MatchString(parts[0]) {
			unitID := parts[0]
			switch {
			case parts[1] == "components" && r.Method == http.MethodGet:
				a.handleGetUnitComponents(w, r, unitID)
				return true
			case parts[1] == "discard-draft" && r.Method == http.MethodPost:
				a.handleDiscardUnitDraft(w, r, unitID)
				return true
			case parts[1] == "rollback" && r.Method == http.MethodPost:
				a.handleRollbackUnitVersion(w, r, unitID)
				return true
			}
		}

	// --- Live Remnawave Sync ---
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/api/v1/remnawave/connections/"):
		rest := strings.TrimPrefix(p, "/api/v1/remnawave/connections/")
		parts := strings.Split(rest, "/")
		if len(parts) == 2 && agentIDPattern.MatchString(parts[0]) && parts[1] == "sync" {
			a.handleRemnawaveSync(w, r, parts[0])
			return true
		}
	}

	return false
}

func scanHealthAction(s taskScanner) (map[string]any, error) {
	var id, targetType, targetID, actionType, status, riskLevel, estImpact, capReq, metaRaw, linkedTask, errMsg, createdBy string
	var reqConf bool
	var createdAt, updatedAt time.Time
	var executedAt sql.NullTime
	if err := s.Scan(
		&id, &targetType, &targetID, &actionType, &status, &reqConf, &riskLevel,
		&estImpact, &capReq, &metaRaw, &linkedTask, &errMsg, &createdBy,
		&createdAt, &updatedAt, &executedAt,
	); err != nil {
		return nil, err
	}
	meta := map[string]any{}
	_ = json.Unmarshal([]byte(metaRaw), &meta)
	item := map[string]any{
		"id":                    id,
		"target_type":           targetType,
		"target_id":             targetID,
		"action_type":           actionType,
		"status":                status,
		"requires_confirmation": reqConf,
		"risk_level":            riskLevel,
		"estimated_impact":      estImpact,
		"capability_required":   capReq,
		"metadata":              meta,
		"linked_task_id":        linkedTask,
		"error_message":         errMsg,
		"created_by":            createdBy,
		"created_at":            createdAt,
		"updated_at":            updatedAt,
	}
	if executedAt.Valid {
		item["executed_at"] = executedAt.Time
	}
	return item, nil
}

const healthActionInProject = `EXISTS (
	SELECT 1 FROM nodes n WHERE health_actions.target_type='node' AND n.id=health_actions.target_id AND n.project_id=$1
 AND (health_actions.status<>'proposed' OR n.management_mode IS DISTINCT FROM 'agentless')
	UNION ALL SELECT 1 FROM connection_bundles b WHERE health_actions.target_type IN ('flow','connection_unit','bundle') AND b.id=health_actions.target_id AND b.project_id=$1
)`

func (a *APIPlane) handleListHealthActions(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireAny(w, r, "health.view", "health.manage")
	if !ok {
		return
	}
	pid, allowed := a.requireProject(w, r, op)
	if !allowed {
		return
	}
	q := r.URL.Query()
	tType := strings.TrimSpace(q.Get("target_type"))
	tID := strings.TrimSpace(q.Get("target_id"))
	st := strings.TrimSpace(q.Get("status"))
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT id, coalesce(target_type,''), coalesce(target_id,''), coalesce(action_type,''),
		       coalesce(status,'proposed'), requires_confirmation, coalesce(risk_level,'low'),
		       coalesce(estimated_impact,''), coalesce(capability_required,''),
		       coalesce(metadata_json::text,'{}'), coalesce(linked_task_id,''),
		       coalesce(error_message,''), coalesce(created_by,''),
		       created_at, updated_at, executed_at
		FROM health_actions
		WHERE `+healthActionInProject+` AND ($2 = '' OR target_type = $2)
		  AND ($3 = '' OR target_id = $3)
		  AND ($4 = '' OR $4 = 'all' OR status = $4)
		ORDER BY created_at DESC LIMIT 100`, pid, tType, tID, st)
	list := make([]map[string]any, 0)
	if err != nil {
		storageFailure(w)
		return
	} else {
		for rows.Next() {
			if item, err := scanHealthAction(rows); err != nil {
				rows.Close()
				storageFailure(w)
				return
			} else {
				list = append(list, item)
			}
		}
		if err := rows.Err(); err != nil {
			storageFailure(w)
			return
		}

		_ = rows.Close()
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"actions": list, "items": list, "total": len(list)})
}

func (a *APIPlane) handleGetHealthAction(w http.ResponseWriter, r *http.Request, actID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	pid, allowed := a.requireProject(w, r, op)
	if !allowed {
		return
	}
	row := a.db.QueryRowContext(r.Context(), `
		SELECT id, coalesce(target_type,''), coalesce(target_id,''), coalesce(action_type,''),
		       coalesce(status,'proposed'), requires_confirmation, coalesce(risk_level,'low'),
		       coalesce(estimated_impact,''), coalesce(capability_required,''),
		       coalesce(metadata_json::text,'{}'), coalesce(linked_task_id,''),
		       coalesce(error_message,''), coalesce(created_by,''),
		       created_at, updated_at, executed_at
		FROM health_actions WHERE id = $2 AND `+healthActionInProject, pid, actID)
	item, err := scanHealthAction(row)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "health action not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "health action lookup failed"})
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, item)
}

func (a *APIPlane) handleDismissHealthAction(w http.ResponseWriter, r *http.Request, actID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.operate") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	pid, allowed := a.requireProject(w, r, op)
	if !allowed {
		return
	}
	res, err := a.db.ExecContext(r.Context(), `
		UPDATE health_actions SET status = 'dismissed', updated_at = now() WHERE id=$2 AND status='proposed' AND `+healthActionInProject, pid, actID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "dismiss failed"})
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "health action not found"})
		return
	}
	a.recordAudit(r.Context(), op, "health.action.dismiss", "health_action", actID, actID, "Отклонено действие восстановления", true)
	a.handleGetHealthAction(w, r, actID)
}

func (a *APIPlane) handleExecuteHealthAction(w http.ResponseWriter, r *http.Request, actID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.operate") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	pid, allowed := a.requireProject(w, r, op)
	if !allowed {
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	var targetType, targetID, actionType, status, taskID, reason string
	err = tx.QueryRowContext(ctx, `SELECT target_type,target_id,action_type,status,coalesce(linked_task_id,''),coalesce(error_message,'')
        FROM health_actions WHERE id=$2 AND `+healthActionInProject+` FOR UPDATE`, pid, actID).Scan(&targetType, &targetID, &actionType, &status, &taskID, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "health action not found"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}

	var result map[string]any
	respond := func(code int) {
		w.Header().Set("X-Axottle-Engine", "native-go")
		writeJSON(w, code, map[string]any{"ok": status == "succeeded", "id": actID, "action_type": actionType, "status": status, "linked_task_id": taskID, "result": result, "error_message": reason})
	}
	if status != "proposed" {
		if status == "running" && taskID != "" {
			if err = settleHealthTasks(ctx, tx, taskID); err != nil {
				storageFailure(w)
				return
			}
			err = tx.QueryRowContext(ctx, "SELECT status,error_message FROM health_actions WHERE id=$1", actID).Scan(&status, &reason)
			if err != nil || tx.Commit() != nil {
				storageFailure(w)
				return
			}
		}
		respond(200)
		return
	}

	// Local work and its final status share one transaction. For a remote
	// action publish the task and its link atomically, before notifying the node.
	status = "succeeded"
	var timeout time.Duration
	switch actionType {
	case "restart_remnanode", "view_remnanode_logs":
		if targetType != "node" {
			status, reason = "failed", "expected node target"
			break
		}
		kind, payload := "service.restart", `{"service":"docker:remnanode"}`
		timeout = 45 * time.Second
		if actionType == "view_remnanode_logs" {
			kind, payload = "logs.tail", `{"source":"docker:remnanode","lines":120}`
			timeout = 30 * time.Second
		}
		taskID = "tk_" + randomHex(12)
		err = enqueueAgentTask(ctx, tx, taskID, targetID, kind, payload, op.Username)
		if err == errAgentUnavailable {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		status = "running"
	case "drain_node":
		if targetType != "node" {
			status, reason = "failed", "expected node target"
			break
		}
		var res sql.Result
		res, err = tx.ExecContext(ctx, `UPDATE node_group_members SET drained=true WHERE node_id=$1
            AND group_id IN (SELECT id FROM node_groups WHERE project_id=$2)`, targetID, pid)
		if err == nil {
			var n int64
			n, err = res.RowsAffected()
			if n == 0 {
				status, reason = "failed", "node has no pool memberships"
			}
		}
	case "recheck":
		err = refreshAgentFreshness(ctx, tx, pid)
	default:
		status, reason = "failed", "unsupported recovery action"
	}
	if err != nil {
		storageFailure(w)
		return
	}
	updated, err := tx.ExecContext(ctx, `UPDATE health_actions SET status=$2, linked_task_id=nullif($3,''),error_message=$4,
        executed_at=CASE WHEN $2='running' THEN NULL ELSE now() END,updated_at=now() WHERE id=$1 AND status='proposed'`, actID, status, taskID, reason)
	if !changedRow(w, updated, err) {
		return
	}
	if tx.Commit() != nil {
		storageFailure(w)
		return
	}

	if taskID != "" {
		_, result, _, _ = a.waitAgentTask(ctx, targetID, taskID, timeout)
		// The task row is authoritative even when the HTTP client has left.
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := settleHealthTasks(finish, a.db, taskID); err != nil {
			storageFailure(w)
			return
		}
		if err := a.db.QueryRowContext(finish, "SELECT status,error_message FROM health_actions WHERE id=$1", actID).Scan(&status, &reason); err != nil {
			storageFailure(w)
			return
		}
		if status == "running" {
			respond(http.StatusAccepted)
			return
		}
	}
	a.recordAudit(ctx, op, "health.action.execute", targetType, targetID, actionType, "Выполнено действие восстановления: "+actionType, status == "succeeded")
	respond(200)
}

type healthExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// Recover the result after a timeout, a dropped client or a failed final write.
// Never enqueue a second remote action during reconciliation.
func settleHealthTasks(ctx context.Context, db healthExecutor, taskID string) error {
	_, err := db.ExecContext(ctx, `UPDATE health_actions h SET
        status=CASE WHEN t.status='succeeded' THEN 'succeeded' ELSE 'failed' END,
        error_message=CASE WHEN t.status='succeeded' THEN '' ELSE coalesce(nullif(t.error_message,''),'agent task '||t.status) END,
        executed_at=coalesce(t.finished_at,now()),updated_at=now()
        FROM agent_tasks t WHERE h.status='running' AND h.linked_task_id=t.id AND h.target_type='node' AND h.target_id=t.node_id
        AND h.action_type IN ('restart_remnanode','view_remnanode_logs') AND t.status IN ('succeeded','failed','canceled') AND ($1='' OR t.id=$1)`, taskID)
	return err
}

func (a *APIPlane) refreshAgentFreshness(ctx context.Context, pid string) error {
	return refreshAgentFreshness(ctx, a.db, pid)
}
func refreshAgentFreshness(ctx context.Context, db healthExecutor, pid string) error {
	if _, err := db.ExecContext(ctx, `
		UPDATE agents
		SET status = 'offline', updated_at = now()
		WHERE status = 'online' AND last_heartbeat_at IS NOT NULL AND last_heartbeat_at < now() - interval '120 seconds' AND node_id IN (SELECT id FROM nodes WHERE project_id=$1)`, pid); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, `
		UPDATE node_current_status ncs
		SET agent_status = coalesce(ag.status, 'offline')
		FROM agents ag WHERE ag.node_id = ncs.node_id AND ag.node_id IN (SELECT id FROM nodes WHERE project_id=$1 AND management_mode IS DISTINCT FROM 'agentless')`, pid)
	return err
}

func (a *APIPlane) handleHealthRecheck(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireAny(w, r, "health.manage")
	if !ok {
		return
	}
	pid, allowed := a.requireProject(w, r, op)
	if !allowed {
		return
	}
	if err := a.refreshAgentFreshness(r.Context(), pid); err != nil {
		storageFailure(w)
		return
	}
	a.recordAudit(r.Context(), op, "health.recheck", "health", "global", "Health Recheck", "Запущена перепроверка состояния нод", true)
	a.handleHealthSummary(w, r)
}

func parseSinceDuration(raw string, def time.Duration) time.Duration {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return def
	}
	if strings.HasSuffix(raw, "d") {
		if n, err := strconv.Atoi(strings.TrimSuffix(raw, "d")); err == nil && n > 0 {
			return time.Duration(min(n, 90)) * 24 * time.Hour
		}
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return min(d, 90*24*time.Hour)
	}
	return def
}

func (a *APIPlane) handleRealDestinationFailures(w http.ResponseWriter, r *http.Request, unitFilter string) {
	op, ok := a.requireAny(w, r, "health.view", "health.manage", "connection_units.view")
	if !ok {
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	sinceDur := parseSinceDuration(r.URL.Query().Get("since"), 24*time.Hour)
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = min(n, 200)
		}
	}
	sinceTime := time.Now().UTC().Add(-sinceDur)

	rows, err := a.db.QueryContext(r.Context(), `
        SELECT w.connection_unit_id,cb.name,w.domain,coalesce(w.failure_class,'unknown'),coalesce(w.source,''),
               sum(w.failures),sum(w.attempts),max(w.affected_sessions),max(w.observed_at),
               coalesce(jsonb_agg(DISTINCT w.node_id) FILTER (WHERE w.node_id IS NOT NULL AND w.node_id<>''),'[]')::text
        FROM flow_destination_failure_windows w JOIN connection_bundles cb ON cb.id=w.connection_unit_id
        WHERE w.bucket_start >= $1 AND cb.project_id=$2 AND ($3='' OR w.connection_unit_id=$3) AND w.failures>0
        GROUP BY w.connection_unit_id,cb.name,w.domain,w.failure_class,w.source
        ORDER BY sum(w.failures) DESC,max(w.observed_at) DESC,w.connection_unit_id,w.domain,w.failure_class,w.source`, sinceTime, pid, unitFilter)
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	type destination struct {
		Domain   string `json:"domain"`
		Failures int64  `json:"failures"`
		Floor    int64  `json:"confirmed_session_floor"`
	}
	type aggregate struct {
		name         string
		total, floor int64
		seen         time.Time
		domains      map[string]*destination
		classes      map[string]int64
	}
	groups := map[string]*aggregate{}
	nodes, domains := map[string]bool{}, map[string]bool{}
	flat := []map[string]any{}
	var total, floor int64
	for rows.Next() {
		var id, name, domain, class, source, nodeList string
		var failures, attempts, sessions int64
		var at time.Time
		if rows.Scan(&id, &name, &domain, &class, &source, &failures, &attempts, &sessions, &at, &nodeList) != nil {
			storageFailure(w)
			return
		}
		var affected []string
		if json.Unmarshal([]byte(nodeList), &affected) != nil {
			storageFailure(w)
			return
		}
		for _, n := range affected {
			nodes[n] = true
		}
		domains[domain] = true
		total += failures
		// A session can occur in multiple windows and failure classes.
		floor = max(floor, sessions)
		g := groups[id]
		if g == nil {
			g = &aggregate{name: name, domains: map[string]*destination{}, classes: map[string]int64{}}
			groups[id] = g
		}
		g.total += failures
		g.floor = max(g.floor, sessions)
		g.classes[class] += failures
		if at.After(g.seen) {
			g.seen = at
		}
		if g.domains[domain] == nil {
			g.domains[domain] = &destination{Domain: domain}
		}
		d := g.domains[domain]
		d.Failures += failures
		d.Floor = max(d.Floor, sessions)
		if len(flat) < limit {
			flat = append(flat, map[string]any{"connection_unit_id": id, "flow_name": name, "domain": domain, "failure_class": class,
				"source": source, "failures": failures, "attempts": attempts, "affected_sessions": sessions, "last_observed_at": at, "suppressed": false})
		}
	}
	if rows.Err() != nil {
		storageFailure(w)
		return
	}
	flows := make([]map[string]any, 0, len(groups))
	for id, g := range groups {
		primary := ""
		for k, v := range g.classes {
			if v > g.classes[primary] || v == g.classes[primary] && k < primary {
				primary = k
			}
		}
		top := make([]*destination, 0, len(g.domains))
		for _, d := range g.domains {
			top = append(top, d)
		}
		sort.Slice(top, func(i, j int) bool {
			if top[i].Failures == top[j].Failures {
				return top[i].Domain < top[j].Domain
			}
			return top[i].Failures > top[j].Failures
		})
		top = top[:min(len(top), limit)]
		flows = append(flows, map[string]any{"connection_unit_id": id, "flow_id": id, "name": g.name, "flow_name": g.name,
			"total_failures": g.total, "visible_failures": g.total, "suppressed_failures": 0, "affected_sessions": g.floor, "last_observed_at": g.seen,
			"failures": g.total, "visible_domains": len(g.domains), "primary_failure_class": primary, "last_seen_at": g.seen,
			"max_confirmed_session_floor": g.floor, "top_domains": top, "destinations": top, "items": top})
	}
	sort.Slice(flows, func(i, j int) bool {
		if flows[i]["total_failures"] == flows[j]["total_failures"] {
			return flows[i]["flow_id"].(string) < flows[j]["flow_id"].(string)
		}
		return flows[i]["total_failures"].(int64) > flows[j]["total_failures"].(int64)
	})
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, 200, map[string]any{"since": sinceDur.String(), "flows": flows[:min(limit, len(flows))], "failures": flat, "items": flat, "total": len(flat),
		"totals": map[string]any{"affected_flows": len(flows), "visible_failures": total, "total_failures": total, "suppressed_failures": 0,
			"visible_domains": len(domains), "affected_nodes": len(nodes), "max_confirmed_session_floor": floor}})
}

func (a *APIPlane) requireFlowRead(w http.ResponseWriter, r *http.Request, id string) bool {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return false
	}
	if !op.Can("connection_units.view") {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return false
	}
	var projectID string
	if err := a.db.QueryRowContext(r.Context(), `SELECT coalesce(project_id,'') FROM connection_bundles WHERE id=$1`, id).Scan(&projectID); err != nil || !op.allowsResource(r, projectID) {
		writeJSON(w, 404, map[string]string{"error": "flow unavailable"})
		return false
	}
	return true
}

func (a *APIPlane) handleUnitDiagnostics(w http.ResponseWriter, r *http.Request, unitID string) {
	if !a.requireFlowRead(w, r, unitID) {
		return
	}
	ctx := r.Context()
	var overall, compRaw, cause, msg string
	var streak int
	var checked sql.NullTime
	_ = a.db.QueryRowContext(ctx, `
		SELECT coalesce(overall_status,'unknown'), coalesce(components_json::text,'{}'),
		       coalesce(last_failure_cause,''), coalesce(last_failure_message,''),
		       coalesce(failure_streak,0), last_checked_at
		FROM health_unit_status WHERE connection_unit_id = $1`, unitID,
	).Scan(&overall, &compRaw, &cause, &msg, &streak, &checked)
	comp := map[string]any{}
	_ = json.Unmarshal([]byte(compRaw), &comp)

	endpoints := make([]map[string]any, 0)
	if rows, err := a.db.QueryContext(ctx, `
		SELECT node_id, coalesce(block_id,''), coalesce(host,''), port, coalesce(protocol,''),
		       coalesce(sni,''), coalesce(status,'unknown'), coalesce(failure_cause,''),
		       coalesce(latency_ms,0), coalesce(error_message,''), last_checked_at
		FROM health_endpoint_status WHERE connection_unit_id = $1 ORDER BY host ASC, port ASC`, unitID); err != nil {
		storageFailure(w)
		return
	} else {
		for rows.Next() {
			var nid, bid, host, proto, sni, st, fc, em string
			var port, lat int
			var ts sql.NullTime
			if err := rows.Scan(&nid, &bid, &host, &port, &proto, &sni, &st, &fc, &lat, &em, &ts); err != nil {
				rows.Close()
				storageFailure(w)
				return
			}
			ep := map[string]any{
				"node_id": nid, "block_id": bid, "host": host, "port": port,
				"protocol": proto, "sni": sni, "status": st, "failure_cause": fc,
				"latency_ms": lat, "error_message": em,
			}
			if ts.Valid {
				ep["last_checked_at"] = ts.Time
			}
			endpoints = append(endpoints, ep)
		}
		if err := rows.Err(); err != nil {
			storageFailure(w)
			return
		}

		_ = rows.Close()
	}

	egress := make([]map[string]any, 0)
	if rows, err := a.db.QueryContext(ctx, `
		SELECT node_id, coalesce(egress_ip,''), coalesce(observed_country_code,''),
		       coalesce(declared_country_code,''), coalesce(verdict,''), warp_egress, checked_at
		FROM health_node_egress WHERE connection_unit_id = $1 ORDER BY checked_at DESC LIMIT 20`, unitID); err != nil {
		storageFailure(w)
		return
	} else {
		for rows.Next() {
			var nid, ip, obsCC, decCC, verdict string
			var warp bool
			var ts sql.NullTime
			if err := rows.Scan(&nid, &ip, &obsCC, &decCC, &verdict, &warp, &ts); err != nil {
				rows.Close()
				storageFailure(w)
				return
			}
			eg := map[string]any{
				"node_id": nid, "egress_ip": ip, "observed_country_code": obsCC,
				"declared_country_code": decCC, "verdict": verdict, "warp_egress": warp,
			}
			if ts.Valid {
				eg["checked_at"] = ts.Time
			}
			egress = append(egress, eg)
		}
		if err := rows.Err(); err != nil {
			storageFailure(w)
			return
		}

		_ = rows.Close()
	}

	probes, err := a.loadRecentProbes(ctx, unitID, 40)
	if err != nil {
		storageFailure(w)
		return
	}

	out := map[string]any{
		"connection_unit_id":   unitID,
		"overall_status":       overall,
		"components":           comp,
		"last_failure_cause":   cause,
		"last_failure_message": msg,
		"failure_streak":       streak,
		"endpoints":            endpoints,
		"egress":               egress,
		"probes":               probes,
		"sources":              endpoints,
		"items":                probes,
	}
	if checked.Valid {
		out["last_checked_at"] = checked.Time
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, out)
}

func (a *APIPlane) loadRecentProbes(ctx context.Context, unitID string, limit int) ([]map[string]any, error) {
	list := make([]map[string]any, 0)
	rows, err := a.db.QueryContext(ctx, `
		SELECT id, coalesce(node_id,''), coalesce(route_rule_block_id,''), coalesce(probe_level,''),
		       coalesce(probe_type,''), coalesce(target,''), coalesce(status,''),
		       coalesce(latency_ms,0), coalesce(error_code,''), coalesce(error_message,''), checked_at,
        CASE WHEN details_json->>'source'='axottle_xray' THEN jsonb_strip_nulls(jsonb_build_object(
        'path', details_json->>'path', 'check_kind',details_json->>'check_kind','site_http',details_json->'site_http',
        'active_revision',details_json->>'active_revision','node_source',details_json->>'node_source',
        'timing',CASE WHEN details_json->'timing'->>'phase' IN ('connect','tls','response','complete')
           THEN jsonb_build_object('entry_family',CASE WHEN details_json#>>'{timing,entry_family}' IN ('ipv4','ipv6')
              THEN details_json#>>'{timing,entry_family}' END,'phase',details_json#>>'{timing,phase}',
            'connect_ms',CASE WHEN jsonb_typeof(details_json#>'{timing,connect_ms}')='number' THEN details_json#>'{timing,connect_ms}' END,
            'tls_ms',CASE WHEN jsonb_typeof(details_json#>'{timing,tls_ms}')='number' THEN details_json#>'{timing,tls_ms}' END,
            'response_ms',CASE WHEN jsonb_typeof(details_json#>'{timing,response_ms}')='number' THEN details_json#>'{timing,response_ms}' END) END,
        'paths_known',details_json->'paths_known','expected_paths',details_json->'expected_paths','checked_paths',details_json->'checked_paths')) END
        FROM synthetic_probes
		WHERE connection_unit_id = $1
		ORDER BY checked_at DESC LIMIT $2`, unitID, limit)
	if err != nil {
		return nil, err
	} else {
		for rows.Next() {
			var id int64
			var nid, rbid, plevel, ptype, target, st, ecode, emsg string
			var lat int
			var ts time.Time
			var detail []byte
			if err := rows.Scan(&id, &nid, &rbid, &plevel, &ptype, &target, &st, &lat, &ecode, &emsg, &ts, &detail); err != nil {
				rows.Close()
				return nil, err
			}
			list = append(list, map[string]any{
				"id":                  id,
				"node_id":             nid,
				"route_rule_block_id": rbid,
				"details":             json.RawMessage(detail),
				"probe_level":         plevel,
				"probe_type":          ptype,
				"target":              target,
				"status":              st,
				"latency_ms":          lat,
				"error_code":          ecode,
				"error_message":       emsg,
				"checked_at":          ts,
			})
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}

		_ = rows.Close()
	}
	return list, nil
}

func (a *APIPlane) handleUnitTimeline(w http.ResponseWriter, r *http.Request, unitID string) {
	if !a.requireFlowRead(w, r, unitID) {
		return
	}
	sinceDur := parseSinceDuration(r.URL.Query().Get("since"), 7*24*time.Hour)
	limit := 120
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = min(n, 300)
		}
	}
	sinceTime := time.Now().UTC().Add(-sinceDur)
	events := make([]map[string]any, 0)

	// 1. Version publish/apply events
	if rows, err := a.db.QueryContext(r.Context(), `
		SELECT id, version_number, coalesce(status,''), coalesce(created_by,''), coalesce(message,''), coalesce(applied_at, created_at)
		FROM connection_bundle_versions
		WHERE bundle_id = $1 AND coalesce(applied_at, created_at) >= $2
		ORDER BY version_number DESC LIMIT 40`, unitID, sinceTime); err != nil {
		storageFailure(w)
		return
	} else {
		for rows.Next() {
			var id, st, by, msg string
			var verNum int
			var ts time.Time
			if err := rows.Scan(&id, &verNum, &st, &by, &msg, &ts); err != nil {
				rows.Close()
				storageFailure(w)
				return
			}
			if msg == "" {
				msg = fmt.Sprintf("Версия v%d (%s)", verNum, st)
			}
			events = append(events, map[string]any{
				"id":          "ver_" + id,
				"kind":        "version." + st,
				"type":        "version",
				"severity":    "info",
				"title":       fmt.Sprintf("v%d · %s", verNum, st),
				"message":     msg,
				"actor":       by,
				"occurred_at": ts,
				"created_at":  ts,
			})
		}
		if err := rows.Err(); err != nil {
			storageFailure(w)
			return
		}

		_ = rows.Close()
	}

	// 2. Non-ok synthetic probe transitions (plus latest probes)
	if rows, err := a.db.QueryContext(r.Context(), `
		SELECT id, coalesce(node_id,''), coalesce(probe_type,''), coalesce(target,''),
		       coalesce(status,''), coalesce(latency_ms,0), coalesce(error_message,''), checked_at
		FROM synthetic_probes
		WHERE connection_unit_id = $1 AND checked_at >= $2
		ORDER BY checked_at DESC LIMIT $3`, unitID, sinceTime, limit); err != nil {
		storageFailure(w)
		return
	} else {
		for rows.Next() {
			var id int64
			var nid, ptype, target, st, emsg string
			var lat int
			var ts time.Time
			if err := rows.Scan(&id, &nid, &ptype, &target, &st, &lat, &emsg, &ts); err != nil {
				rows.Close()
				storageFailure(w)
				return
			}
			sev := "info"
			if st != "ok" && st != "healthy" && st != "pass" {
				sev = "warning"
			}
			msg := emsg
			if msg == "" {
				msg = fmt.Sprintf("%s → %s (%dms)", ptype, st, lat)
			}
			events = append(events, map[string]any{
				"id":          fmt.Sprintf("probe_%d", id),
				"kind":        "probe." + ptype,
				"type":        "probe",
				"node_id":     nid,
				"severity":    sev,
				"status":      st,
				"title":       target,
				"message":     msg,
				"latency_ms":  lat,
				"occurred_at": ts,
				"created_at":  ts,
			})
		}
		if err := rows.Err(); err != nil {
			storageFailure(w)
			return
		}

		_ = rows.Close()
	}

	sort.Slice(events, func(i, j int) bool {
		return events[i]["occurred_at"].(time.Time).After(events[j]["occurred_at"].(time.Time))
	})
	if len(events) > limit {
		events = events[:limit]
	}

	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{
		"connection_unit_id": unitID,
		"events":             events,
		"items":              events,
		"total":              len(events),
	})
}

func (a *APIPlane) handleUnitBSCheckReports(w http.ResponseWriter, r *http.Request, unitID string) {
	if !a.requireFlowRead(w, r, unitID) {
		return
	}
	var overall, compRaw string
	var checked sql.NullTime
	_ = a.db.QueryRowContext(r.Context(), `
		SELECT coalesce(overall_status,'unknown'), coalesce(components_json::text,'{}'), last_checked_at
		FROM health_unit_status WHERE connection_unit_id = $1`, unitID,
	).Scan(&overall, &compRaw, &checked)
	comp := map[string]any{}
	_ = json.Unmarshal([]byte(compRaw), &comp)

	reports := make([]map[string]any, 0)
	if checked.Valid {
		reports = append(reports, map[string]any{
			"id":                 "bs_" + unitID,
			"connection_unit_id": unitID,
			"overall":            overall,
			"bscheck":            comp["bscheck"],
			"bscheck_base":       comp["bscheck_base"],
			"block_results":      comp["block_results"],
			"checked_at":         checked.Time,
		})
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{
		"connection_unit_id": unitID,
		"overall":            overall,
		"reports":            reports,
		"items":              reports,
		"block_results":      comp["block_results"],
	})
}

func (a *APIPlane) handleGetUnitComponents(w http.ResponseWriter, r *http.Request, unitID string) {
	if !a.requireFlowRead(w, r, unitID) {
		return
	}
	ctx := r.Context()

	resources := make([]map[string]any, 0)
	if rows, err := a.db.QueryContext(ctx, `
		SELECT id, coalesce(version_id,''), resource_type, resource_id, external_system,
		       coalesce(ownership,''), last_synced_at, coalesce(metadata_json::text,'{}'), created_at
		FROM flow_generated_resources
		WHERE bundle_id = $1 ORDER BY created_at DESC LIMIT 200`, unitID); err != nil {
		storageFailure(w)
		return
	} else {
		for rows.Next() {
			var id, verID, rtype, rid, extsys, own, metaRaw string
			var synced sql.NullTime
			var cr time.Time
			if err := rows.Scan(&id, &verID, &rtype, &rid, &extsys, &own, &synced, &metaRaw, &cr); err != nil {
				rows.Close()
				storageFailure(w)
				return
			}
			meta := map[string]any{}
			_ = json.Unmarshal([]byte(metaRaw), &meta)
			item := map[string]any{
				"id": id, "version_id": verID, "resource_type": rtype, "resource_id": rid,
				"external_system": extsys, "ownership": own, "metadata": meta, "created_at": cr,
			}
			if synced.Valid {
				item["last_synced_at"] = synced.Time
			}
			resources = append(resources, item)
		}
		if err := rows.Err(); err != nil {
			storageFailure(w)
			return
		}

		_ = rows.Close()
	}

	profiles := make([]map[string]any, 0)
	if rows, err := a.db.QueryContext(ctx, `
		SELECT id, config_role, coalesce(remnawave_config_profile_id,''), name, version,
		       coalesce(ownership,''), coalesce(status,''), coalesce(remnawave_subscription_template_id,''),
		       created_at, updated_at
		FROM flow_generated_config_profiles
		WHERE bundle_id = $1 ORDER BY config_role ASC`, unitID); err != nil {
		storageFailure(w)
		return
	} else {
		for rows.Next() {
			var id, role, rwID, name, own, st, subID string
			var ver int
			var cr, up time.Time
			if err := rows.Scan(&id, &role, &rwID, &name, &ver, &own, &st, &subID, &cr, &up); err != nil {
				rows.Close()
				storageFailure(w)
				return
			}
			profiles = append(profiles, map[string]any{
				"id": id, "config_role": role, "remnawave_config_profile_id": rwID,
				"name": name, "version": ver, "ownership": own, "status": st,
				"remnawave_subscription_template_id": subID, "created_at": cr, "updated_at": up,
			})
		}
		if err := rows.Err(); err != nil {
			storageFailure(w)
			return
		}

		_ = rows.Close()
	}

	contribs := make([]map[string]any, 0)
	if rows, err := a.db.QueryContext(ctx, `
		SELECT c.id, c.node_id, coalesce(n.name,''), coalesce(c.version_id,''), c.profile_role,
		       coalesce(c.inbound_tags_json::text,'[]'), coalesce(c.outbound_tags_json::text,'[]'),
		       coalesce(c.status,''), c.applied_at, c.updated_at
		FROM node_config_contributions c
		LEFT JOIN nodes n ON n.id = c.node_id
		WHERE c.bundle_id = $1 ORDER BY n.name ASC`, unitID); err != nil {
		storageFailure(w)
		return
	} else {
		for rows.Next() {
			var id, nid, nname, verID, role, inbRaw, outRaw, st string
			var appAt sql.NullTime
			var up time.Time
			if err := rows.Scan(&id, &nid, &nname, &verID, &role, &inbRaw, &outRaw, &st, &appAt, &up); err != nil {
				rows.Close()
				storageFailure(w)
				return
			}
			inbs := []any{}
			outs := []any{}
			_ = json.Unmarshal([]byte(inbRaw), &inbs)
			_ = json.Unmarshal([]byte(outRaw), &outs)
			item := map[string]any{
				"id": id, "node_id": nid, "node_name": nname, "version_id": verID,
				"profile_role": role, "inbound_tags": inbs, "outbound_tags": outs,
				"status": st, "updated_at": up,
			}
			if appAt.Valid {
				item["applied_at"] = appAt.Time
			}
			contribs = append(contribs, item)
		}
		if err := rows.Err(); err != nil {
			storageFailure(w)
			return
		}

		_ = rows.Close()
	}

	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{
		"connection_unit_id": unitID,
		"resources":          resources,
		"config_profiles":    profiles,
		"contributions":      contribs,
		"components":         resources,
		"items":              resources,
	})
}

func (a *APIPlane) restoreBundleGraphFromVersion(ctx context.Context, unitID, versionID, workState, projectID string) error {
	if err := a.ensureConfiguratorTable(ctx); err != nil {
		return err
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var canRestore bool
	if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,84)) AND NOT EXISTS(SELECT 1 FROM core_flow_apply_operations WHERE project_id=$1 AND flow_id=$2 AND status IN ('reconciliation_required','removing'))`, projectID, unitID).Scan(&canRestore); err != nil {
		return err
	}
	if !canRestore {
		return errors.New("flow apply in progress")
	}
	var draft, active string
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(draft_version_id,''), coalesce(active_version_id,'') FROM connection_bundles WHERE id=$1 AND project_id=$2 FOR UPDATE`, unitID, projectID).Scan(&draft, &active); err != nil {
		return err
	}
	if draft == "" || draft == active {
		return errors.New("no separate draft version")
	}
	if workState == "clean" {
		versionID = active
	}
	var snapRaw, sourcePlan string
	err = tx.QueryRowContext(ctx, `
		SELECT coalesce(graph_snapshot_json::text,''),coalesce(to_jsonb(v)->>'compile_plan_id','')
		FROM connection_bundle_versions v
		WHERE bundle_id = $1 AND id = $2`, unitID, versionID,
	).Scan(&snapRaw, &sourcePlan)
	if err != nil || strings.TrimSpace(snapRaw) == "" || snapRaw == "{}" {
		return errors.New("version snapshot not found")
	}

	var snap struct {
		Layout json.RawMessage         `json:"layout"`
		Blocks []flowconfig.GraphBlock `json:"blocks"`
		Edges  []flowconfig.GraphEdge  `json:"edges"`
	}
	if err := json.Unmarshal([]byte(snapRaw), &snap); err != nil {
		return fmt.Errorf("invalid snapshot json: %w", err)
	}
	if err := flowstore.RestoreRelays(ctx, tx, unitID, sourcePlan, snap.Blocks); err != nil {
		return err
	}
	if err := normalizeGraph(snap.Blocks, snap.Edges); err != nil {
		return err
	}
	var graphID string
	if err := tx.QueryRowContext(ctx, `
		SELECT id FROM flow_graphs WHERE bundle_id = $1 AND version_id=$2 ORDER BY updated_at DESC LIMIT 1 FOR UPDATE`, unitID, draft,
	).Scan(&graphID); err != nil {
		return errors.New("draft graph not found")
	}

	if err := replaceDraft(ctx, tx, projectID, unitID, graphID, snap.Blocks, snap.Edges); err != nil {
		return err
	}
	if len(snap.Layout) == 0 || string(snap.Layout) == "null" {
		snap.Layout = json.RawMessage("{}")
	}
	// A version may contain editor metadata unknown to today's compiler.
	// Keep it while carrying over identifiers and routing priority resolved above.
	snapRaw, err = restoredDraftSnapshot(snapRaw, snap.Blocks, snap.Edges)
	if err != nil {
		return err
	}
	// A restored snapshot starts a distinct draft. Cached plans and apply receipts
	// keep their historical version IDs and cannot be selected for this graph.
	restored := "ver_" + randomHex(12)
	if _, err := tx.ExecContext(ctx, `INSERT INTO connection_bundle_versions
 (id,bundle_id,version_number,version_type,status,graph_snapshot_json,normalized_model_json,created_by,message)
 SELECT $1,$2,(SELECT coalesce(max(version_number),0)+1 FROM connection_bundle_versions WHERE bundle_id=$2),
 'draft','draft',$3::jsonb,'{}'::jsonb,'admin','Restore draft from version '||$4::text`, restored, unitID, snapRaw, versionID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE flow_graphs SET version_id=$3,layout_json=$2::jsonb,updated_at=greatest(clock_timestamp(),updated_at+interval '1 microsecond') WHERE id=$1`, graphID, string(snap.Layout), restored); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE connection_bundles SET draft_version_id=$3, work_state=$2,status=CASE WHEN $2='clean' THEN 'applied' ELSE 'ready_to_apply' END,updated_at=now() WHERE id=$1`, unitID, workState, restored); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *APIPlane) handleDiscardUnitDraft(w http.ResponseWriter, r *http.Request, unitID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.edit") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	pid, allowed := a.requireProject(w, r, op)
	if !allowed {
		return
	}
	var activeVerID, name string
	err := a.db.QueryRowContext(r.Context(), `
		SELECT coalesce(active_version_id,''), coalesce(name,'') FROM connection_bundles WHERE id = $1 AND project_id=$2`, unitID, pid,
	).Scan(&activeVerID, &name)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "flow not found"})
		return
	}
	if activeVerID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "flow has no applied version to restore"})
		return
	}
	if err := a.restoreBundleGraphFromVersion(r.Context(), unitID, activeVerID, "clean", pid); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	a.recordAudit(r.Context(), op, "flow.discard_draft", "connection_unit", unitID, name, "Отменён черновик Flow", true)
	a.handleGetFlowGraph(w, r, unitID)
}

func (a *APIPlane) handleRollbackUnitVersion(w http.ResponseWriter, r *http.Request, unitID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.edit") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	pid, allowed := a.requireProject(w, r, op)
	if !allowed {
		return
	}
	var req struct {
		VersionID string `json:"version_id"`
	}
	_ = decodeJSONLimit(r, &req, 16<<10)
	verID := strings.TrimSpace(req.VersionID)
	var name, activeVer string
	if err := a.db.QueryRowContext(r.Context(), `
		SELECT coalesce(name,''), coalesce(active_version_id,'') FROM connection_bundles WHERE id = $1 AND project_id=$2`, unitID, pid,
	).Scan(&name, &activeVer); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "flow not found"})
		return
	}
	if verID == "" {
		// Pick previous applied version before activeVer
		_ = a.db.QueryRowContext(r.Context(), `
			SELECT id FROM connection_bundle_versions
			WHERE bundle_id = $1 AND status = 'applied' AND id <> $2
			ORDER BY version_number DESC LIMIT 1`, unitID, activeVer,
		).Scan(&verID)
	}
	if verID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no target version available for rollback"})
		return
	}
	if err := a.restoreBundleGraphFromVersion(r.Context(), unitID, verID, "dirty", pid); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	a.recordAudit(r.Context(), op, "flow.rollback", "connection_unit", unitID, name, "Откат черновика Flow к версии "+verID, true)
	a.handleGetFlowGraph(w, r, unitID)
}

func (a *APIPlane) handleRemnawaveSync(w http.ResponseWriter, r *http.Request, connID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("remnawave.manage") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	pid, allowed := a.requireProject(w, r, op)
	if !allowed {
		return
	}
	cid, apiURL, token, revision, err := a.remnaSnapshot(r.Context(), pid, connID)
	if err == sql.ErrNoRows {
		writeJSON(w, 404, map[string]string{"error": "connection not found"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	if apiURL == "" || token == "" {
		writeJSON(w, 503, map[string]string{"error": "connection incomplete"})
		return
	}

	out := map[string]any{"connection_id": cid}
	failed := []string{}
	var nodes []any
	var cause string
	for _, resource := range []struct{ path, field string }{
		{remnaNodes, "nodes_count"},
		{remnaProfiles, "config_profiles_count"},
		{remnaSquads, "squads_count"},
	} {
		list, issue := fetchRemnaItems(r.Context(), apiURL, token, resource.path)
		if issue != "" {
			failed = append(failed, resource.path)
			if cause == "" {
				cause = issue
			} else if cause != issue {
				cause = "remnawave.partial"
			}
			continue
		}
		out[resource.field] = len(list)
		if resource.path == remnaNodes {
			nodes = list
		}
	}
	status, code := "connected", http.StatusOK
	success := len(failed) == 0
	if !success {
		status, code = "partial", http.StatusBadGateway
	}
	if len(failed) == 3 {
		status = "error"
	}
	// Only commit the node snapshot together with the successful sync timestamp.
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	var lastSync sql.NullTime
	var nextRevision string
	err = tx.QueryRowContext(r.Context(), `UPDATE remnawave_connections SET status=CASE WHEN $3 THEN 'connected' ELSE 'error' END,
 last_sync_at=CASE WHEN $3 THEN now() ELSE last_sync_at END,last_test_at=now() WHERE id=$1 AND project_id=$2 AND xmin::text=$4
 RETURNING last_sync_at,xmin::text`, cid, pid, success, revision).Scan(&lastSync, &nextRevision)
	if err == sql.ErrNoRows {
		connectionChanged(w)
		return
	}
	if err == nil && success {
		_, err = replaceRemnawaveNodes(r.Context(), tx, pid, cid, nodes)
	}
	if err != nil || tx.Commit() != nil {
		writeJSON(w, 500, map[string]string{"error": "sync result could not be saved"})
		return
	}
	key := remnaListKey{pid, cid, nextRevision, remnaNodes}
	a.remnawave.startSnapshot(key, true)
	if success {
		a.remnawave.remember(key, nodes)
	}
	a.recordAudit(r.Context(), op, "remnawave.sync", "remnawave_connection", cid, cid, "Синхронизация с Remnawave: "+status, success)
	out["ok"], out["status"], out["failed_resources"] = success, status, failed
	out["snapshot_saved"] = success
	out["revision"] = nextRevision
	if !success {
		out["error"] = "Remnawave sync " + status
		out["code"] = cause
	}
	if lastSync.Valid {
		out["synced_at"] = lastSync.Time
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, code, out)
}
