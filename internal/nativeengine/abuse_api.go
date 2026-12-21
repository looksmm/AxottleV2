package nativeengine

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// Legacy cases have no project column. Unattributed records can be
// inspected by a global reviewer on a single-project installation only.
const abuseScope = `((i.node_id IS NOT NULL OR i.connection_unit_id IS NOT NULL OR
 ($2::boolean AND (SELECT count(*)=1 AND bool_and(id=$1) FROM projects)))
 AND (i.node_id IS NULL OR EXISTS(SELECT FROM nodes WHERE id=i.node_id AND project_id=$1))
 AND (i.connection_unit_id IS NULL OR EXISTS(SELECT FROM connection_bundles WHERE id=i.connection_unit_id AND project_id=$1)))`

func (a *APIPlane) abuseProject(w http.ResponseWriter, r *http.Request) (*Operator, string, bool) {
	op, ok := a.abuseReader(w, r, false)
	if !ok {
		return nil, "", false
	}
	pid, ok := a.requireProject(w, r, op)
	if ok && !op.allowsResource(r, pid) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return nil, "", false
	}
	return op, pid, ok
}

// Reads can wait behind a migration. Check the same operator and scope again
// before releasing data. A global read may include unattributed legacy cases.
func (a *APIPlane) confirmAbuseRead(w http.ResponseWriter, r *http.Request, op *Operator, pid string) (*Operator, bool) {
	current, _, ok := a.authenticateOperator(r, nil)
	if !ok || current.ID != op.ID || !current.allowsResource(r, pid) ||
		!(current.Can("abuse.view") || current.Can("abuse.manage")) ||
		(op.GlobalProjects || op.IsBootstrapSuperuser) && !(current.GlobalProjects || current.IsBootstrapSuperuser) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return nil, false
	}
	return current, true
}

func (a *APIPlane) handleAbuseRuntime(w http.ResponseWriter, r *http.Request) {
	compact := r.URL.Query().Get("view") == "items"
	op, ok := a.abuseReader(w, r, !compact)
	if !ok {
		return
	}
	pid, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	ctx := r.Context()
	var raw []byte
	var run abuseRun
	err := a.db.QueryRowContext(ctx, "SELECT value_json FROM system_settings WHERE key='antiabuse.runtime'").Scan(&raw)
	if !errors.Is(err, sql.ErrNoRows) && (err != nil || json.Unmarshal(raw, &run) != nil) {
		storageFailure(w)
		return
	}
	rows, err := a.db.QueryContext(ctx, "SELECT id,name FROM nodes WHERE project_id=$1 AND status='active' AND management_mode='axottle_managed' ORDER BY name", pid)
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	seen := map[string]abuseNode{}
	for _, n := range run.Nodes {
		if n.Project == pid {
			seen[n.ID] = n
		}
	}
	type node struct {
		Name string `json:"name"`
		*abuseNode
	}
	out := []node{}
	for rows.Next() {
		var id, name string
		if rows.Scan(&id, &name) != nil {
			storageFailure(w)
			return
		}
		v, found := seen[id]
		if !found {
			v.ID = id
			v.Snapshot = "waiting"
		}
		out = append(out, node{name, &v})
	}
	if rows.Err() != nil {
		storageFailure(w)
		return
	}
	var telegram bool
	var supported bool
	if err = a.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='axottle_watch' AND c.relname='abuse_alerts')`).Scan(&supported); err != nil {
		storageFailure(w)
		return
	}
	if supported {
		err = a.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM axottle_watch.runtime r JOIN axottle_watch.scope s ON s.singleton=r.singleton
   WHERE s.project_id=$1 AND r.updated_at>now()-interval '2 minutes' AND r.value_json->>'abuse_telegram_ready'='true')`, pid).Scan(&telegram)
		if err != nil {
			storageFailure(w)
			return
		}
	}
	if compact {
		if _, ok := a.confirmAbuseRead(w, r, op, pid); !ok {
			return
		}
	}
	writeJSON(w, 200, map[string]any{"project": pid, "now": time.Now().UTC(), "at": run.At, "revision": run.Revision, "nodes": out, "telegram_ready": telegram})
}

// The list view does not read the potentially large action and note histories.
const caseFields = `'id',i.id,'status',i.status,'severity',i.severity,'user_uuid',coalesce(i.user_uuid,''),'user_username',i.user_username,
 'node_id',coalesce(i.node_id,''),'node_name',coalesce((SELECT name FROM nodes WHERE id=i.node_id),''),'connection_unit_id',coalesce(i.connection_unit_id,''),
 'title',i.title,'summary',i.summary,'trigger_type',i.trigger_type,'detected_by',i.detected_by,
 'evidence',i.evidence_json,'closed_reason',i.closed_reason,'closed_by',i.closed_by,'opened_at',i.opened_at,'resolved_at',i.resolved_at,'updated_at',i.updated_at`
const caseData = `jsonb_build_object(` + caseFields + `,
 'suggested_actions',i.suggested_actions_json,'executed_actions',i.executed_actions_json,'notes',i.notes_json)`
const caseItem = `jsonb_build_object(` + caseFields + `)`

func (a *APIPlane) handleGetAbuseIncident(w http.ResponseWriter, r *http.Request, id string) {
	op, pid, ok := a.abuseProject(w, r)
	if !ok {
		return
	}
	var raw json.RawMessage
	compact := r.URL.Query().Get("view") == "items"
	data := caseData
	if compact {
		data = caseItem
	}
	err := a.db.QueryRowContext(r.Context(), `SELECT `+data+` FROM abuse_incidents i WHERE `+abuseScope+` AND i.id=$3`, pid, op.GlobalProjects || op.IsBootstrapSuperuser, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "incident not found"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	current, ok := a.confirmAbuseRead(w, r, op, pid)
	if !ok {
		return
	}
	if compact {
		writeJSON(w, 200, map[string]any{"project": pid, "can_manage": current.Can("abuse.manage"), "item": raw})
		return
	}
	writeJSON(w, 200, raw)
}
func (a *APIPlane) handleListAbuseSignals(w http.ResponseWriter, r *http.Request) {
	a.abuseList(w, r, true)
}
func (a *APIPlane) handleListAbuseIncidents(w http.ResponseWriter, r *http.Request) {
	a.abuseList(w, r, false)
}
func (a *APIPlane) abuseList(w http.ResponseWriter, r *http.Request, signals bool) {
	op, pid, ok := a.abuseProject(w, r)
	if !ok {
		return
	}
	params := r.URL.Query()
	compact := params.Get("view") == "items"
	node := params.Get("node_id")
	if node == "" {
		node = params.Get("node")
	}
	args := []any{pid, op.GlobalProjects || op.IsBootstrapSuperuser, node}
	name := "incidents"
	var query string
	if signals {
		name = "signals"
		// Scope both sides independently. A moved or removed incident does
		// not remove the signal or expose a cross-project link.
		query = `SELECT jsonb_build_object('id',s.id,'detected_at',s.detected_at,'source',s.source,'node_id',coalesce(s.node_id,''),
  'node_name',coalesce((SELECT name FROM nodes WHERE id=s.node_id),''),'user_username',s.user_username,'signal_type',s.signal_type,
  'severity',s.severity,'metric',s.metric_json,'threshold',s.threshold_json,'incident_id',coalesce(i.id,'')),s.total
  FROM (SELECT i.*,count(*) OVER() AS total FROM abuse_signals i WHERE ` + abuseScope + ` AND ($3='' OR i.node_id=$3)
    ORDER BY i.detected_at DESC,i.id DESC LIMIT 100) s
  LEFT JOIN abuse_incidents i ON i.id=s.incident_id AND ` + abuseScope + `
  ORDER BY s.detected_at DESC,s.id DESC`
	} else {
		data := caseData
		if compact {
			data = caseItem
		}
		query = `SELECT ` + data + `,count(*) over() FROM abuse_incidents i WHERE ` + abuseScope + ` AND ($3='' OR i.node_id=$3)
 AND ($4 IN ('','all') OR i.status=$4) ORDER BY (i.status='open') DESC,i.opened_at DESC,i.id DESC LIMIT 100`
		args = append(args, params.Get("status"))
	}
	rows, err := a.db.QueryContext(r.Context(), query, args...)
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	list := []json.RawMessage{}
	total := 0
	for rows.Next() {
		var entry json.RawMessage
		if rows.Scan(&entry, &total) != nil {
			storageFailure(w)
			return
		}
		list = append(list, entry)
	}
	if rows.Err() != nil {
		storageFailure(w)
		return
	}
	current, ok := a.confirmAbuseRead(w, r, op, pid)
	if !ok {
		return
	}
	response := map[string]any{"items": list, "total": total, "can_manage": current.Can("abuse.manage")}
	if compact {
		response["project"] = pid
	} else {
		response[name] = list
	}
	writeJSON(w, 200, response)
}
func (a *APIPlane) handleCloseAbuseIncident(w http.ResponseWriter, r *http.Request, id string) {
	op, pid, ok := a.abuseProject(w, r)
	if !ok {
		return
	}
	if !op.Can("abuse.manage") {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return
	}
	var req struct{ Status, Resolution, Reason string }
	if r.ContentLength != 0 && decodeJSONLimit(r, &req, 8192) != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid incident body"})
		return
	}
	st := req.Status
	if st == "" {
		st = req.Resolution
	}
	if st == "" {
		st = "resolved"
		if strings.HasSuffix(r.URL.Path, "/dismiss") {
			st = "false_positive"
		}
	}
	if st != "resolved" && st != "false_positive" || req.Resolution != "" && req.Resolution != st ||
		len(req.Reason) > 2048 || strings.ContainsRune(req.Reason, '\x00') {
		writeJSON(w, 400, map[string]string{"error": "invalid resolution"})
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	// A single UPDATE can retain the old project snapshot while it waits on
	// the incident. Pin the incident first, then its current node and Flow.
	var node, flow sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT i.node_id,i.connection_unit_id FROM abuse_incidents i
 WHERE i.id=$3 AND i.status='open' AND `+abuseScope+` FOR UPDATE OF i`, pid, op.GlobalProjects || op.IsBootstrapSuperuser, id).Scan(&node, &flow)
	var locked string
	if err == nil && node.Valid {
		err = tx.QueryRowContext(ctx, "SELECT id FROM nodes WHERE id=$1 AND project_id=$2 FOR SHARE", node.String, pid).Scan(&locked)
	}
	if err == nil && flow.Valid {
		err = tx.QueryRowContext(ctx, "SELECT id FROM connection_bundles WHERE id=$1 AND project_id=$2 FOR SHARE", flow.String, pid).Scan(&locked)
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "resource not found"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	current, _, ok := a.authenticateOperator(r, tx)
	if !ok || current.ID != op.ID || !current.Can("abuse.manage") || !current.allowsResource(r, pid) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	result, err := tx.ExecContext(ctx, `WITH closed AS (
 UPDATE abuse_incidents i SET status=$4,closed_by=$5,closed_reason=$6,resolved_at=statement_timestamp(),updated_at=statement_timestamp()
 WHERE `+abuseScope+` AND i.id=$3 AND i.status='open'
 RETURNING id,closed_by,status,closed_reason,resolved_at
 ), event AS (
 INSERT INTO abuse_incident_events(incident_id,actor,event_type,message,at)
 SELECT id,closed_by,status,closed_reason,resolved_at FROM closed
 RETURNING incident_id,actor,event_type,at
 )
 INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,summary,status,metadata_json,created_at)
 SELECT 'admin',actor,'abuse.incident.closed','abuse_incident',incident_id,'Обработан инцидент Anti-abuse','ok',
 jsonb_build_object('resolution',event_type,'project_id',$1::text),at FROM event`,
		pid, current.GlobalProjects || current.IsBootstrapSuperuser, id, st, current.Username, strings.TrimSpace(req.Reason))
	if !changedRow(w, result, err) {
		return
	}
	if tx.Commit() != nil {
		storageFailure(w)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "id": id, "status": st})
}
func (a *APIPlane) handleAbuseSummary(w http.ResponseWriter, r *http.Request) {
	op, pid, ok := a.abuseProject(w, r)
	if !ok {
		return
	}
	var topSignal string
	var opened, total, critical, resolved, fp, signals, daily, active, applied int
	err := a.db.QueryRowContext(r.Context(), `SELECT
 coalesce((SELECT signal_type FROM abuse_signals i WHERE `+abuseScope+` AND detected_at>now()-interval '24 hours' GROUP BY signal_type ORDER BY count(*) DESC,max(detected_at) DESC LIMIT 1),''),
 count(*) FILTER(WHERE status='open'),count(*),count(*) FILTER(WHERE status='open' AND severity='critical'),
 count(*) FILTER(WHERE status='resolved' AND resolved_at>now()-interval '24 hours'),
 count(*) FILTER(WHERE status='false_positive' AND resolved_at>now()-interval '24 hours'),
 (SELECT count(*) FROM abuse_signals i WHERE `+abuseScope+`),
 (SELECT count(*) FROM abuse_signals i WHERE `+abuseScope+` AND detected_at>now()-interval '24 hours'),
 (SELECT count(*) FROM abuse_qos_overrides q JOIN nodes n ON n.id=q.node_id WHERE n.project_id=$1 AND q.state='active' AND q.revoked_at IS NULL AND (q.expires_at IS NULL OR q.expires_at>now())),
 (SELECT count(*) FROM abuse_qos_overrides q JOIN nodes n ON n.id=q.node_id WHERE n.project_id=$1 AND q.created_at>now()-interval '24 hours')
 FROM abuse_incidents i WHERE `+abuseScope, pid, op.GlobalProjects || op.IsBootstrapSuperuser).Scan(&topSignal, &opened, &total, &critical, &resolved, &fp, &signals, &daily, &active, &applied)
	if err != nil {
		storageFailure(w)
		return
	}
	if _, ok := a.confirmAbuseRead(w, r, op, pid); !ok {
		return
	}
	state := "healthy"
	if opened > 0 || active > 0 {
		state = "watch"
	}
	if critical > 0 {
		state = "alert"
	}
	writeJSON(w, 200, map[string]any{"top_signal_type": topSignal, "open_incidents": opened, "total_incidents": total, "signals_count": signals, "generated_at": time.Now().UTC(), "overall": state,
		"critical_incidents": critical, "resolved_24h": resolved, "false_positives_24h": fp, "signals_24h": daily, "active_slowdowns": active, "slowdowns_applied_24h": applied,
		"summary": map[string]int{"open": opened, "total": total, "signals": signals}})
}
