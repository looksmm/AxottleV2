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
	return op, pid, ok
}
func (a *APIPlane) handleAbuseRuntime(w http.ResponseWriter, r *http.Request) {
	op, ok := a.abuseReader(w, r, true)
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
	writeJSON(w, 200, map[string]any{"now": time.Now().UTC(), "at": run.At, "revision": run.Revision, "nodes": out, "telegram_ready": telegram})
}

// The list view does not read the potentially large action and note histories.
const caseFields = `'id',i.id,'status',i.status,'severity',i.severity,'user_uuid',coalesce(i.user_uuid,''),'user_username',i.user_username,
 'node_id',coalesce(i.node_id,''),'node_name',coalesce((SELECT name FROM nodes WHERE id=i.node_id),''),'connection_unit_id',coalesce(i.connection_unit_id,''),
 'title',i.title,'summary',i.summary,'trigger_type',i.trigger_type,'detected_by',i.detected_by,
 'evidence',i.evidence_json,'closed_reason',i.closed_reason,'closed_by',i.closed_by,'opened_at',i.opened_at,'resolved_at',i.resolved_at,'updated_at',i.updated_at`
const caseData = `jsonb_build_object(` + caseFields + `,
 'suggested_actions',i.suggested_actions_json,'executed_actions',i.executed_actions_json,'notes',i.notes_json)`

func (a *APIPlane) handleGetAbuseIncident(w http.ResponseWriter, r *http.Request, id string) {
	op, pid, ok := a.abuseProject(w, r)
	if !ok {
		return
	}
	var raw json.RawMessage
	err := a.db.QueryRowContext(r.Context(), `SELECT `+caseData+` FROM abuse_incidents i WHERE `+abuseScope+` AND i.id=$3`, pid, op.GlobalProjects || op.IsBootstrapSuperuser, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "incident not found"})
		return
	}
	if err != nil {
		storageFailure(w)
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
		query = `SELECT jsonb_build_object('id',i.id,'detected_at',i.detected_at,'source',i.source,'node_id',coalesce(i.node_id,''),
  'node_name',coalesce((SELECT name FROM nodes WHERE id=i.node_id),''),'user_username',i.user_username,'signal_type',i.signal_type,'severity',i.severity,'metric',i.metric_json,'threshold',i.threshold_json,
  'incident_id',coalesce(i.incident_id,'')),count(*) OVER() FROM abuse_signals i WHERE ` + abuseScope + ` AND ($3='' OR i.node_id=$3)
  ORDER BY i.detected_at DESC,i.id DESC LIMIT 100`
	} else {
		data := caseData
		if compact {
			data = `jsonb_build_object(` + caseFields + `)`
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
	response := map[string]any{"items": list, "total": total, "can_manage": op.Can("abuse.manage")}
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
	if st != "resolved" && st != "false_positive" || len(req.Reason) > 2048 || req.Resolution != "" && req.Resolution != st {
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
	result, err := tx.ExecContext(ctx, `UPDATE abuse_incidents i SET status=$4,closed_by=$5,closed_reason=$6,resolved_at=now(),updated_at=now()
 WHERE `+abuseScope+` AND i.id=$3 AND i.status='open'`, pid, op.GlobalProjects || op.IsBootstrapSuperuser, id, st, op.Username, strings.TrimSpace(req.Reason))
	if !changedRow(w, result, err) {
		return
	}
	_, err = tx.ExecContext(ctx, `WITH event AS (INSERT INTO abuse_incident_events(incident_id,actor,event_type,message) VALUES($1,$2,$3,$4))
 INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,summary,status,metadata_json)
 VALUES('admin',$2,'abuse.incident.closed','abuse_incident',$1,'Обработан инцидент Anti-abuse','ok',jsonb_build_object('resolution',$3::text,'project_id',$5::text))`, id, op.Username, st, strings.TrimSpace(req.Reason), pid)
	if err != nil || tx.Commit() != nil {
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
