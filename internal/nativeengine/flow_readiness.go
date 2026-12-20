package nativeengine

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
)

// A draft can have its own id even immediately after Apply. Its presence does
// not by itself mean that there are unsaved changes.
func flowState(status, work, active, draft, pending, revision, observed, observedVersion string, checked, since sql.NullTime, ttl time.Duration) (map[string]any, bool) {
	changed := active == "" || (draft != "" && draft != active && status != "applied")
	desired, applied, transition := "matches_applied", "active", "idle"
	if changed {
		desired = "changes_waiting"
	}
	if active == "" {
		desired = "initial_draft"
		applied = "not_applied"
	}
	switch {
	case status == "archived" || work == "archived":
		desired = "archived"
		applied = "archived"
	case pending != "":
		transition = "reconciliation_required"
		desired = "review_required"
		applied = "unknown"
	case status == "apply_failed" || work == "apply_failed":
		transition = "failed"
		desired = "review_required"
	case work == "applying" || status == "applying":
		desired = "applying"
		transition = "applying"
	case work == "drift_detected":
		applied = "drift_detected"
		desired = "review_required"
	case status == "ready_to_apply" && changed:
		desired = "ready_to_apply"
	case status == "validating":
		desired = "validating"
	}
	freshness := "unknown"
	if checked.Valid {
		freshness = "fresh"
		if (observedVersion != "" && observedVersion != active) || time.Since(checked.Time) > ttl || time.Until(checked.Time) > time.Minute || since.Valid && since.Time.After(checked.Time) {
			freshness = "stale"
		}
	}
	switch observed {
	case "ok":
		observed = "healthy"
	case "down":
		observed = "critical"
	case "warning":
		observed = "degraded"
	case "healthy", "degraded", "critical", "unsupported":
	default:
		observed = "unknown"
	}
	if pending != "" {
		freshness = "unknown"
	}
	if freshness != "fresh" || applied == "archived" || active == "" {
		observed = "unknown"
	}
	observation := map[string]any{"freshness": freshness, "status": observed}
	if checked.Valid {
		observation["last_checked_at"] = checked.Time
	}
	return map[string]any{
		"desired":  map[string]any{"status": desired, "version_id": draft, "has_unapplied_changes": changed},
		"applied":  map[string]any{"status": applied, "transition": transition, "version_id": active, "pending_plan_id": pending, "pending_revision": revision},
		"observed": observation,
	}, observed == "healthy"
}

type flowPort struct {
	Port     uint16 `json:"port"`
	Protocol string `json:"protocol"`
}
type inletCheck struct {
	flowPort
	Status  string     `json:"status"`
	Checked *time.Time `json:"checked_at,omitempty"`
}
type readinessMember struct {
	Mode      string       `json:"management_mode,omitempty"`
	RelayName string       `json:"relay_name,omitempty"`
	ID        string       `json:"node_id"`
	Name      string       `json:"node_name"`
	Role      string       `json:"role"`
	Online    bool         `json:"online"`
	Service   string       `json:"service"`
	Inlets    []inletCheck `json:"inlets"`
}
type readinessFlow struct {
	Version string            `json:"active_version_id"`
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Status  string            `json:"overall_status"`
	Members []readinessMember `json:"members"`
	Pending bool              `json:"pending"`
}
type readinessSnapshot struct {
	Flows    []readinessFlow `json:"flows"`
	CanCheck bool            `json:"can_check"`
	Queued   int             `json:"queued"`
	Waiting  int             `json:"waiting"`
}

// Older contributions have a base64-encoded JSON string. Decode only the
// inbound inventory and never pass through configuration or agent output.
type flowInbound struct {
	Tag            string
	Port           uint16
	Protocol       string
	StreamSettings struct{ Network, Security string }
}

func contributionInbounds(raw, tags []byte, role string) []flowInbound {
	if len(raw) > 0 && raw[0] == '"' {
		var encoded string
		if json.Unmarshal(raw, &encoded) != nil {
			return nil
		}
		raw = []byte(encoded)
		if !strings.HasPrefix(strings.TrimSpace(encoded), "{") {
			decoded, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return nil
			}
			raw = decoded
		}
	}
	var fragment struct{ Inbounds []flowInbound }
	var owned []string
	if json.Unmarshal(raw, &fragment) != nil || json.Unmarshal(tags, &owned) != nil {
		return nil
	}
	var result []flowInbound
	for _, in := range fragment.Inbounds {
		// Entry tags may be rewritten when binding the public inbound. A shared
		// transit profile can include other flows and must always match by tag.
		if !slices.Contains(owned, in.Tag) && !(role == "entry" && len(fragment.Inbounds) == 1 && len(owned) == 1) {
			continue
		}
		result = append(result, in)
	}

	return result
}

func contributionPorts(raw, tags []byte, role string) []flowPort {
	var result []flowPort
	for _, in := range contributionInbounds(raw, tags, role) {
		if in.Port == 0 || in.Protocol != "vless" {
			continue
		}
		protocol := "tcp"
		switch in.StreamSettings.Network {
		case "quic", "kcp", "mkcp":
			protocol = "udp"
		case "", "tcp", "raw", "ws", "http", "httpupgrade", "xhttp", "splithttp", "grpc", "h2":
		default:
			continue
		}
		t := flowPort{in.Port, protocol}
		if !slices.Contains(result, t) {
			result = append(result, t)
		}
	}
	return result
}

func (a *APIPlane) readReadiness(ctx context.Context, pid, id string) (readinessSnapshot, error) {
	rows, err := a.db.QueryContext(ctx, `
 WITH applied AS (
 SELECT cb.id,cb.name,cb.active_version_id, cb.project_id,`+observedUnitSQL+` AS observed,
 EXISTS (SELECT FROM core_flow_apply_operations o WHERE o.project_id=cb.project_id AND o.flow_id=cb.id AND o.status='reconciliation_required') pending
 FROM connection_bundles cb LEFT JOIN health_unit_status hus ON hus.connection_unit_id=cb.id
 WHERE cb.project_id=$1 AND ($2='' OR cb.id=$2) AND coalesce(cb.active_version_id,'')<>''
 AND cb.status<>'archived' AND cb.work_state<>'archived'
 )
 SELECT b.id,b.name,b.active_version_id,b.observed,b.pending,n.id,n.name,c.profile_role,coalesce(n.management_mode,''),
 coalesce(a.status='online' AND a.last_heartbeat_at>=now()-interval '120 seconds',false),
 CASE WHEN s.updated_at>=now()-interval '3 minutes' THEN
 CASE WHEN 'active' IN (s.services_json->>'docker:remnanode',s.services_json->>'remnanode.service') THEN 'active'
 WHEN s.services_json->>'docker:remnanode' IN ('failed','inactive') THEN 'inactive' ELSE 'unknown' END ELSE 'unknown' END,
 c.body_fragment_json,c.inbound_tags_json,j.results,
 CASE WHEN c.profile_role='entry' THEN coalesce((
  SELECT relay.name FROM connection_bundle_versions v
  CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(v.graph_snapshot_json->'blocks')='array'
    THEN v.graph_snapshot_json->'blocks' ELSE '[]' END) block
  JOIN nodes relay ON relay.id=block#>>'{data,relay_id}' AND relay.project_id=b.project_id
  WHERE v.id=b.active_version_id AND v.bundle_id=b.id AND block->>'type'='tcp_relay'
   AND block#>>'{data,target_id}'=n.id LIMIT 1
 ),'') ELSE '' END
 FROM applied b
 LEFT JOIN node_config_contributions c ON c.bundle_id=b.id AND c.status='active' AND c.version_id=b.active_version_id
 LEFT JOIN nodes n ON n.id=c.node_id AND n.project_id=b.project_id AND n.status<>'removed'
 `+flowAgentJoins+`
 LEFT JOIN LATERAL (
  SELECT jsonb_agg(latest) AS results FROM (
   SELECT DISTINCT ON (req->>'port',req->>'protocol')
    req->'port' AS port,req->'protocol' AS protocol,t.finished_at AS checked_at,
    CASE WHEN t.status='succeeded' THEN result->'free' END AS free,
    CASE WHEN t.status='succeeded' THEN result->'supported' END AS supported
   FROM agent_tasks t
   CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(t.payload_json->'targets')='array'
    THEN t.payload_json->'targets' ELSE '[]' END) req
   LEFT JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(t.result_json->'targets')='array'
    THEN t.result_json->'targets' ELSE '[]' END) result
    ON result->'port'=req->'port' AND result->'protocol'=req->'protocol'
   WHERE t.node_id=n.id AND t.agent_id=a.id AND t.kind='listener.inspect'
    AND t.created_by IN ('axottle-watch','flow-readiness')
    AND t.created_at>=greatest(now()-interval '12 minutes',c.applied_at)
    AND t.created_at<=now() AND (t.finished_at IS NULL OR t.finished_at BETWEEN t.created_at AND now()+interval '1 minute')
   ORDER BY req->>'port',req->>'protocol',t.created_at DESC,t.id DESC
  ) latest
 ) j ON true ORDER BY b.name,b.id,c.profile_role,n.name,n.id`, pid, id)
	report := readinessSnapshot{Flows: []readinessFlow{}}
	if err != nil {
		return report, err
	}
	defer rows.Close()
	for rows.Next() {
		var f readinessFlow
		var node, name, role sql.NullString
		var m readinessMember
		var fragment, tags, result []byte

		if err := rows.Scan(&f.ID, &f.Name, &f.Version, &f.Status, &f.Pending, &node, &name, &role, &m.Mode, &m.Online, &m.Service, &fragment, &tags, &result, &m.RelayName); err != nil {
			return report, err
		}
		if len(report.Flows) == 0 || report.Flows[len(report.Flows)-1].ID != f.ID {
			f.Members = []readinessMember{}
			report.Flows = append(report.Flows, f)
		}
		if !node.Valid {
			continue
		}
		m.ID, m.Name, m.Role = node.String, name.String, role.String
		m.Inlets = []inletCheck{}
		var inspect []struct {
			flowPort
			Supported bool
			Free      *bool
			Checked   *time.Time `json:"checked_at"`
		}
		valid := m.Online && !f.Pending && json.Unmarshal(result, &inspect) == nil
		for _, port := range contributionPorts(fragment, tags, m.Role) {
			check := inletCheck{flowPort: port, Status: "unknown"}
			if valid {
				for _, v := range inspect {
					if v.flowPort == port && v.Supported && v.Free != nil && v.Checked != nil {
						check.Checked = v.Checked
						check.Status = "listening"
						if *v.Free {
							check.Status = "missing"
						}
						break
					}
				}
			}
			m.Inlets = append(m.Inlets, check)
		}
		last := &report.Flows[len(report.Flows)-1]
		last.Members = append(last.Members, m)
	}
	return report, rows.Err()
}

func (a *APIPlane) handleFlowReadiness(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	post := r.Method == http.MethodPost
	if !op.Can("connection_units.view") || post && !op.Can("nodes.operate") {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return
	}
	pid, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	id := healthFlowFilter(r)
	report, err := a.readReadiness(r.Context(), pid, id)
	if err != nil {
		storageFailure(w)
		return
	}
	if post && id != "" && len(report.Flows) == 0 {
		writeJSON(w, 404, map[string]string{"error": "No active Flow in this project"})
		return
	}
	if post {
		queued, waiting, err := a.inspectInlets(r.Context(), pid, report)
		if err != nil {
			storageFailure(w)
			return
		}
		a.recordAudit(r.Context(), op, "flow.readiness.check", "project", pid, "Flow", "Проверка портов активных входов", true)
		report, err = a.readReadiness(r.Context(), pid, id)
		if err != nil {
			storageFailure(w)
			return
		}
		report.Queued, report.Waiting = queued, waiting
	}
	report.CanCheck = op.Can("nodes.operate")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, report)
}

// A shared node is inspected once per batch. Only the server-side inventory
// determines the target ports. No endpoint, host or command is supplied by the UI.
func (a *APIPlane) inspectInlets(ctx context.Context, pid string, report readinessSnapshot) (int, int, error) {
	targets := map[string][]flowPort{}
	for _, f := range report.Flows {
		if f.Pending {
			continue
		}
		for _, m := range f.Members {
			if !m.Online {
				continue
			}
			for _, in := range m.Inlets {
				if !slices.Contains(targets[m.ID], in.flowPort) {
					targets[m.ID] = append(targets[m.ID], in.flowPort)
				}
			}
		}
	}
	nodes := make([]string, 0, len(targets))
	for id := range targets {
		nodes = append(nodes, id)
	}
	sort.Strings(nodes)
	if len(nodes) == 0 {
		return 0, 0, nil
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('flow.readiness'),hashtext($1))`, pid); err != nil {
		return 0, 0, err
	}
	ids := []string{}
	for _, node := range nodes {
		for ports := range slices.Chunk(targets[node], 64) {
			payload, err := json.Marshal(map[string]any{"targets": ports})
			if err != nil {
				return 0, 0, err
			}
			taskID := "tk_" + randomHex(12)
			res, err := tx.ExecContext(ctx, `INSERT INTO agent_tasks(id,node_id,agent_id,kind,payload_json,status,created_by)
     SELECT $1,n.id,a.id,'listener.inspect',$2::jsonb,'pending','flow-readiness'
     FROM nodes n JOIN agents a ON a.node_id=n.id
     WHERE n.id=$3 AND n.project_id=$4 AND n.status<>'removed' AND n.management_mode IS DISTINCT FROM 'agentless' AND a.status='online' AND a.last_heartbeat_at>=now()-interval '120 seconds'
     AND NOT EXISTS(SELECT FROM agent_tasks t WHERE t.node_id=n.id AND t.agent_id=a.id AND t.kind='listener.inspect'
      AND t.created_by='flow-readiness' AND t.created_at>now()-interval '20 seconds' AND t.payload_json=$2::jsonb)
     FOR SHARE OF n`, taskID, payload, node, pid)
			if err != nil {
				return 0, 0, err
			}
			if n, err := res.RowsAffected(); err != nil {
				return 0, 0, err
			} else if n > 0 {
				ids = append(ids, taskID)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	if a.agents != nil {
		for _, node := range nodes {
			a.agents.NotifyTarget(node)
		}
	}
	wait := time.NewTimer(6 * time.Second)
	defer wait.Stop()
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	pending := len(ids)
	for pending > 0 {
		if err := a.db.QueryRowContext(ctx, `SELECT count(*) FROM agent_tasks WHERE id=ANY($1::text[]) AND status IN ('pending','leased','running')`, ids).Scan(&pending); err != nil {
			return len(ids), pending, err
		}
		if pending == 0 {
			break
		}
		select {
		case <-ctx.Done():
			return len(ids), pending, ctx.Err()
		case <-wait.C:
			return len(ids), pending, nil
		case <-poll.C:
		}
	}
	return len(ids), pending, nil
}
