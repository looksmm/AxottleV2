package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/looksmm/AxottleV2-engine/runtime/coredata"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/auth"
)

func (a *APIPlane) handleAuthHealthRemnawave(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	switch {
	case r.Method == http.MethodGet && p == "/api/v1/auth/permissions":
		a.handleAuthPermissions(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/settings/general":
		a.handleGetSettings(w, r)
		return true
	case r.Method == http.MethodPatch && p == "/api/v1/settings/general":
		a.handleUpdateSettings(w, r)
		return true
	case r.Method == http.MethodGet && (p == "/api/v1/audit" || p == "/api/v1/audit-log"):
		a.handleListAudit(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/health/summary":
		a.handleHealthSummary(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/health/incidents":
		a.handleHealthIncidents(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/health/nodes":
		a.handleHealthNodes(w, r)
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/api/v1/health/nodes/"):
		id := strings.TrimPrefix(p, "/api/v1/health/nodes/")
		if !strings.Contains(id, "/") && agentIDPattern.MatchString(id) {
			a.handleHealthNodeOne(w, r, id)
			return true
		}
	case r.Method == http.MethodGet && p == "/api/v1/health/connection-units":
		a.handleHealthConnectionUnits(w, r)
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/api/v1/health/connection-units/"):
		id := strings.TrimPrefix(p, "/api/v1/health/connection-units/")
		if !strings.Contains(id, "/") && agentIDPattern.MatchString(id) && id != "analytics" {
			a.handleHealthConnectionUnitOne(w, r, id)
			return true
		}
	case r.Method == http.MethodGet && p == "/api/v1/remnawave/connections":
		a.handleListRemnawaveConnections(w, r)
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/api/v1/remnawave/connections/"):
		rest := strings.TrimPrefix(p, "/api/v1/remnawave/connections/")
		parts := strings.Split(rest, "/")
		if len(parts) == 1 && agentIDPattern.MatchString(parts[0]) {
			a.handleGetRemnawaveConnection(w, r, parts[0])
			return true
		}
		if len(parts) == 2 && agentIDPattern.MatchString(parts[0]) {
			switch parts[1] {
			case "runtime":
				a.handleRemnawaveRuntime(w, r, parts[0])
				return true
			case "user-sync":
				a.handleRemnawaveUserSync(w, r, parts[0])
				return true
			}
		}
	}
	return false
}

func (a *APIPlane) handleAuthPermissions(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{
		"groups":                 auth.PermissionRegistry(),
		"permissions":            op.Permissions,
		"is_admin":               op.IsAdmin,
		"is_bootstrap_superuser": op.IsBootstrapSuperuser,
	})
}

func (a *APIPlane) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("settings.view") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT key, value_json FROM system_settings
		WHERE key IN ('panel.name','panel.language','panel.timezone') ORDER BY key`)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "settings unavailable"})
		return
	}
	defer rows.Close()
	values := map[string]json.RawMessage{}
	for rows.Next() {
		var k string
		var v []byte
		if err := rows.Scan(&k, &v); err != nil {
			rows.Close()
			storageFailure(w)
			return
		}
		values[k] = append([]byte(nil), v...)
	}
	if err := rows.Err(); err != nil {
		storageFailure(w)
		return
	}

	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"settings": values, "can_manage": op.Can("settings.manage")})
}

func (a *APIPlane) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("settings.manage") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	var req coredata.PreferencePatch
	if err := decodeJSONLimit(r, &req, 16<<10); err != nil || len(req.Settings) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid settings payload"})
		return
	}
	if err := coredata.SavePreferencesAuthorized(r.Context(), a.db, req, func(tx *sql.Tx) (string, bool) {
		current, _, ok := a.authenticateOperator(r, tx)
		if !ok || current.ID != op.ID || !current.Can("settings.manage") || !current.Can("settings.view") {
			return "", false
		}
		return current.Username, true
	}); err != nil {
		if errors.Is(err, coredata.ErrPreferenceDenied) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "settings permission required"})
			return
		}
		code := http.StatusInternalServerError
		message := "settings update failed"
		if errors.Is(err, coredata.ErrPreferenceChanged) {
			code, message = http.StatusConflict, err.Error()
		} else if errors.Is(err, coredata.ErrInvalidPreference) {
			code = http.StatusBadRequest
			message = err.Error()
		}
		writeJSON(w, code, map[string]string{"error": message})
		return
	}
	a.handleGetSettings(w, r)
}

func (a *APIPlane) handleListAudit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("audit.view") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	q := r.URL.Query()
	if q.Get("view") == "feed" {
		a.auditFeed(w, r, op, q)
		return
	}
	limit := 100
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = min(n, 300)
		}
	}
	offset := 0
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			offset = n
		}
	}
	category := strings.TrimSpace(q.Get("category"))
	if category == "all" {
		category = ""
	}
	resTypeFilter := strings.TrimSpace(q.Get("resource_type"))
	resIDFilter := strings.TrimSpace(q.Get("resource_id"))
	if resIDFilter == "" {
		resIDFilter = strings.TrimSpace(q.Get("node_id"))
	}
	statusFilter := strings.TrimSpace(q.Get("status"))
	if statusFilter == "all" {
		statusFilter = ""
	}
	search := strings.TrimSpace(q.Get("q"))
	if search == "" {
		search = strings.TrimSpace(q.Get("search"))
	}
	searchLike := ""
	if search != "" {
		searchLike = "%" + search + "%"
	}
	isGlobal := op.IsBootstrapSuperuser || op.GlobalProjects

	var total int
	if err := a.db.QueryRowContext(r.Context(), `
		SELECT count(*)
		FROM audit_log
		WHERE ($1 OR metadata_json->>'project_id' IN (SELECT project_id FROM admin_projects WHERE admin_id = $2))
		  AND ($3 = '' OR coalesce(category,'') = $3)
		  AND ($4 = '' OR coalesce(resource_type,'') = $4)
		  AND ($5 = '' OR coalesce(resource_id,'') = $5)
		  AND ($6 = '' OR coalesce(status,'') = $6)
		  AND ($7 = '' OR coalesce(action,'') ILIKE $7 OR coalesce(summary,'') ILIKE $7 OR coalesce(resource_name,'') ILIKE $7 OR coalesce(actor_id,'') ILIKE $7)`,
		isGlobal, op.ID, category, resTypeFilter, resIDFilter, statusFilter, searchLike,
	).Scan(&total); err != nil {
		storageFailure(w)
		return
	}

	rows, err := a.db.QueryContext(r.Context(), `
		SELECT id, coalesce(actor_type,''), coalesce(actor_id,''), coalesce(action,''),
		       coalesce(category,''), coalesce(resource_type,''), coalesce(resource_id,''),
		       coalesce(resource_name,''), coalesce(summary,''), coalesce(status,''),
		       coalesce(method,''), coalesce(path,''), coalesce(ip,''), created_at
		FROM audit_log
		WHERE ($1 OR metadata_json->>'project_id' IN (SELECT project_id FROM admin_projects WHERE admin_id = $2))
		  AND ($3 = '' OR coalesce(category,'') = $3)
		  AND ($4 = '' OR coalesce(resource_type,'') = $4)
		  AND ($5 = '' OR coalesce(resource_id,'') = $5)
		  AND ($6 = '' OR coalesce(status,'') = $6)
		  AND ($7 = '' OR coalesce(action,'') ILIKE $7 OR coalesce(summary,'') ILIKE $7 OR coalesce(resource_name,'') ILIKE $7 OR coalesce(actor_id,'') ILIKE $7)
		ORDER BY id DESC LIMIT $8 OFFSET $9`,
		isGlobal, op.ID, category, resTypeFilter, resIDFilter, statusFilter, searchLike, limit, offset,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "audit unavailable"})
		return
	}
	defer rows.Close()
	entries := make([]map[string]any, 0)
	for rows.Next() {
		var id int64
		var actorType, actorID, action, cat, resType, resID, resName, summary, status, method, path, ip string
		var created time.Time
		if rows.Scan(&id, &actorType, &actorID, &action, &cat, &resType, &resID, &resName, &summary, &status, &method, &path, &ip, &created) != nil {
			storageFailure(w)
			return
		} else {
			entries = append(entries, map[string]any{
				"id":            id,
				"actor_type":    actorType,
				"actor_id":      actorID,
				"action":        action,
				"category":      cat,
				"resource_type": resType,
				"resource_id":   resID,
				"resource_name": resName,
				"summary":       summary,
				"status":        status,
				"method":        method,
				"path":          path,
				"ip":            ip,
				"created_at":    created,
			})
		}
	}
	if err := rows.Err(); err != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{
		"entries":  entries,
		"items":    entries,
		"total":    total,
		"limit":    limit,
		"offset":   offset,
		"has_more": offset+len(entries) < total,
	})
}

func (a *APIPlane) requestProjectID(ctx context.Context, op *Operator, r *http.Request) (string, bool) {
	pid := strings.TrimSpace(r.Header.Get("X-Axottle-Project"))
	for _, value := range r.URL.Query()["project_id"] {
		if id := strings.TrimSpace(value); id != "" {
			if pid != "" && id != pid {
				return "", false
			}
			pid = id
		}
	}
	if pid != "" {
		if !op.CanAccessProject(pid) {
			return "", false
		}
		return pid, true
	}
	if op.IsBootstrapSuperuser || op.GlobalProjects {
		var first string
		err := a.db.QueryRowContext(ctx, `SELECT id FROM projects ORDER BY created_at, id LIMIT 1`).Scan(&first)
		return first, err == nil
	}
	if len(op.ProjectIDs) > 0 {
		return op.ProjectIDs[0], true
	}
	return "", false
}

func (a *APIPlane) requireProject(w http.ResponseWriter, r *http.Request, op *Operator) (string, bool) {
	pid, ok := a.requestProjectID(r.Context(), op, r)
	if !ok {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
	}
	return pid, ok
}

// Only current observations describe live routes. Deployment state is
// independent, and a pending reconciliation invalidates the observation.
const sampleTTLSQL = `CASE WHEN hus.components_json->>'source'='axottle_xray'
 AND hus.components_json->>'ttl_seconds' IN ('1200','2100','3900') THEN (hus.components_json->>'ttl_seconds')::int ELSE 900 END`
const observedUnitSQL = `CASE WHEN hus.last_checked_at IS NULL
 OR hus.last_checked_at < now() - make_interval(secs=>` + sampleTTLSQL + `)
 OR hus.last_checked_at > now() + interval '1 minute'
 OR nullif(hus.components_json->>'active_revision','') IS NOT NULL
    AND hus.components_json->>'active_revision' IS DISTINCT FROM cb.active_version_id
 OR EXISTS (SELECT 1 FROM node_config_contributions c WHERE c.bundle_id=cb.id
 AND c.status='active' AND c.applied_at > hus.last_checked_at)
 OR EXISTS (SELECT 1 FROM core_flow_apply_operations o WHERE o.flow_id=cb.id
 AND o.project_id=cb.project_id AND o.status='reconciliation_required')
 THEN 'unknown' ELSE coalesce(hus.overall_status,'unknown') END`

// A project view includes every node. A selected Flow can use both explicit
// bundle membership and active contributions from shared exit profiles.
func healthFlowFilter(r *http.Request) string {
	if id := r.URL.Query().Get("flow_id"); id != "" {
		return id
	}
	return r.URL.Query().Get("connection_unit_id")
}

const healthNodeFilter = ` AND ($2='' OR EXISTS (
    SELECT 1 FROM connection_bundles b WHERE b.id=$2 AND b.project_id=n.project_id AND
    (EXISTS (SELECT 1 FROM connection_bundle_nodes bn WHERE bn.bundle_id=b.id AND bn.node_id=n.id)
     OR EXISTS (SELECT 1 FROM node_config_contributions c WHERE c.bundle_id=b.id AND c.node_id=n.id AND c.status='active'))
))`

func (a *APIPlane) handleHealthSummary(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireAny(w, r, "health.view", "health.manage")
	if !ok {
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	ctx := r.Context()

	var warpOK, warpBad, warpUnknown int
	var totalNodes, agentlessNodes, onlineNodes, offlineNodes, healthyNodes, degradedNodes int
	rows, err := a.db.QueryContext(ctx, `
		SELECT `+agentStatusSQL+` AS agent_st,
		       coalesce(w.health,ncs.health_status,n.health_status,'unknown') AS health_st,w.health IS NOT NULL, coalesce(w.warp,''),
		       EXISTS(SELECT 1 FROM node_suppressions ns WHERE ns.node_id = n.id AND ns.state = 'active' AND (ns.expires_at IS NULL OR ns.expires_at > now())) AS suppressed
		FROM nodes n
		LEFT JOIN agents a ON a.node_id = n.id
		LEFT JOIN node_current_status ncs ON ncs.node_id = n.id
		`+a.workloadJoin(ctx)+` WHERE n.status <> 'removed' AND (n.status<>'imported' OR a.id IS NOT NULL) AND ($1 = '' OR n.project_id = $1)`+healthNodeFilter, pid, healthFlowFilter(r))
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var agSt, hSt string
		var sup, watched bool
		var warp string
		if err := rows.Scan(&agSt, &hSt, &watched, &warp, &sup); err != nil {
			storageFailure(w)
			return
		}
		if agSt == "agentless" {
			agentlessNodes++
			continue
		}
		totalNodes++
		switch warp {
		case "healthy":
			warpOK++
		case "degraded":
			warpBad++
		case "unknown":
			warpUnknown++
		}
		if agSt == "online" {
			onlineNodes++
			if hSt == "ok" || hSt == "healthy" || (!watched && hSt == "unknown") {
				healthyNodes++
			} else if !sup && hSt != "unknown" {
				degradedNodes++
			}
		} else {
			offlineNodes++
			if !sup {
				degradedNodes++
			}
		}
	}
	if rows.Err() != nil {
		storageFailure(w)
		return
	}
	_ = rows.Close()

	var totalUnits, healthyUnits, degradedUnits, criticalUnits int
	uRows, err := a.db.QueryContext(ctx, `
		SELECT `+observedUnitSQL+`
		FROM connection_bundles cb
		LEFT JOIN health_unit_status hus ON hus.connection_unit_id = cb.id
		WHERE ($1 = '' OR cb.project_id = $1) AND ($2='' OR cb.id=$2)`, pid, healthFlowFilter(r))
	if err != nil {
		storageFailure(w)
		return
	}
	defer uRows.Close()
	for uRows.Next() {
		var st string
		if err := uRows.Scan(&st); err != nil {
			storageFailure(w)
			return
		}
		totalUnits++
		if st == "healthy" || st == "ok" {
			healthyUnits++
		} else if st == "critical" || st == "down" {
			criticalUnits++
		} else if st == "degraded" || st == "warning" {
			degradedUnits++
		}
	}
	if uRows.Err() != nil {
		storageFailure(w)
		return
	}
	_ = uRows.Close()

	overall := "healthy"
	if criticalUnits > 0 {
		overall = "critical"
	} else if degradedNodes > 0 || degradedUnits > 0 {
		overall = "degraded"
	} else if totalUnits > healthyUnits || totalNodes > healthyNodes+degradedNodes {
		overall = "unknown"
	}
	var incidentsCount int
	if err := a.db.QueryRowContext(ctx, "SELECT count(*) "+a.incidentScope(r.Context()), pid, healthFlowFilter(r)).Scan(&incidentsCount); err != nil {
		storageFailure(w)
		return
	}

	var proposed int
	if err := a.db.QueryRowContext(ctx, "SELECT count(*) FROM health_actions WHERE status='proposed' AND "+healthActionInProject, pid).Scan(&proposed); err != nil {
		storageFailure(w)
		return
	}
	nodesSummary := map[string]any{
		"agentless": agentlessNodes,
		"total":     totalNodes,
		"online":    onlineNodes,
		"offline":   offlineNodes,
		"healthy":   healthyNodes,
		"degraded":  degradedNodes,
		"critical":  0,
		"unknown":   max(0, totalNodes-healthyNodes-degradedNodes),
	}
	agentsSummary := map[string]any{
		"total":    totalNodes,
		"healthy":  onlineNodes,
		"online":   onlineNodes,
		"offline":  offlineNodes,
		"degraded": 0,
		"critical": offlineNodes,
		"unknown":  0,
	}
	unitsSummary := map[string]any{
		"total":    totalUnits,
		"healthy":  healthyUnits,
		"degraded": degradedUnits,
		"critical": criticalUnits,
		"unknown":  max(0, totalUnits-healthyUnits-degradedUnits-criticalUnits),
	}
	warpSummary := map[string]any{"total": warpOK + warpBad + warpUnknown, "healthy": warpOK, "degraded": warpBad, "critical": 0, "unknown": warpUnknown}
	score := 100
	if totalNodes > 0 {
		score = (healthyNodes * 100) / totalNodes
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{
		"overall_status":   overall,
		"status":           overall,
		"score":            score,
		"active_incidents": incidentsCount,
		"proposed_actions": proposed,
		"can_check_flows":  op.Can("nodes.operate") && op.Can("connection_units.view"),
		"incidents_count":  incidentsCount,
		"open_incidents":   incidentsCount,
		"nodes":            nodesSummary,
		"agents":           agentsSummary,
		"routes":           unitsSummary,
		"warp":             warpSummary,
		"connection_units": unitsSummary,
		"nodes_total":      totalNodes,
		"nodes_online":     onlineNodes,
		"nodes_offline":    offlineNodes,
		"nodes_healthy":    healthyNodes,
		"nodes_degraded":   degradedNodes,
		"units_total":      totalUnits,
		"units_healthy":    healthyUnits,
		"units_degraded":   degradedUnits,
		"units_critical":   criticalUnits,
		"summary": map[string]any{
			"overall_status":     overall,
			"score":              score,
			"open_incidents":     incidentsCount,
			"active_incidents":   incidentsCount,
			"proposed_actions":   proposed,
			"critical_incidents": 0,
			"warning_incidents":  incidentsCount,
			"nodes":              nodesSummary,
			"agents":             agentsSummary,
			"routes":             unitsSummary,
			"warp":               warpSummary,
			"connection_units":   unitsSummary,
			"nodes_total":        totalNodes,
			"nodes_online":       onlineNodes,
			"nodes_offline":      offlineNodes,
			"nodes_healthy":      healthyNodes,
			"nodes_degraded":     degradedNodes,
			"units_total":        totalUnits,
			"units_healthy":      healthyUnits,
			"units_degraded":     degradedUnits,
			"units_critical":     criticalUnits,
		},
		"checked_at": time.Now().UTC().Format(time.RFC3339),
	})
}

func (a *APIPlane) handleHealthIncidents(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireAny(w, r, "health.view", "health.manage")
	if !ok {
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	incidents := make([]map[string]any, 0)
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT n.id, n.name, issue.key,issue.title,issue.since
		`+a.incidentScope(r.Context())+`
		ORDER BY n.name ASC`, pid, healthFlowFilter(r))
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var nid, name, key, title string
		var lastHB sql.NullTime
		if err := rows.Scan(&nid, &name, &key, &title, &lastHB); err != nil {
			storageFailure(w)
			return
		}
		ts := time.Now().UTC()
		if lastHB.Valid {
			ts = lastHB.Time
		}
		incidents = append(incidents, map[string]any{
			"id":            "inc_" + key + "_" + nid,
			"problem_key":   key,
			"severity":      "warning",
			"status":        "open",
			"resource_type": "node",
			"resource_id":   nid,
			"resource_name": name,
			"node_id":       nid,
			"node_name":     name,
			"title":         title + " · " + name,
			"message":       title,
			"created_at":    ts,
			"updated_at":    ts,
		})
	}
	if rows.Err() != nil {
		storageFailure(w)
		return
	}
	_ = rows.Close()

	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{
		"incidents": incidents,
		"items":     incidents,
		"total":     len(incidents),
	})
}

func (a *APIPlane) handleHealthNodes(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireAny(w, r, "health.view", "health.manage")
	if !ok {
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT n.id, n.name, `+agentStatusSQL+`,
		       coalesce(w.health,ncs.health_status, n.health_status, 'unknown'),
		       coalesce(ncs.cpu_percent, 0), coalesce(ncs.mem_percent, 0), coalesce(ncs.disk_percent, 0),
		       coalesce(ncs.load_avg_1, 0), coalesce(ncs.uptime_seconds, 0),
		       coalesce(ext.reachability_status, 'unknown'), coalesce(w.services,ext.services_status, 'unknown'),
		       coalesce(w.warp,ext.warp_status, 'unknown'), coalesce(w.incidents->0->>'title',ext.failure_cause, ''),
		       coalesce(a.last_heartbeat_at, ncs.last_heartbeat_at)
		FROM nodes n
		LEFT JOIN agents a ON a.node_id = n.id
		LEFT JOIN node_current_status ncs ON ncs.node_id = n.id
		LEFT JOIN health_node_status_ext ext ON ext.node_id = n.id `+a.workloadJoin(r.Context())+`
		WHERE n.status <> 'removed' AND ($1 = '' OR n.project_id = $1)
		ORDER BY n.name ASC`, pid)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "health nodes unavailable"})
		return
	}
	defer rows.Close()
	list := make([]map[string]any, 0)
	for rows.Next() {
		var nid, name, agSt, hSt, reach, svcSt, warpSt, cause string
		var cpu, mem, disk, l1 float64
		var up int64
		var lastHB sql.NullTime
		if err := rows.Scan(&nid, &name, &agSt, &hSt, &cpu, &mem, &disk, &l1, &up, &reach, &svcSt, &warpSt, &cause, &lastHB); err != nil {
			rows.Close()
			storageFailure(w)
			return
		}
		if agSt == "agentless" {
			list = append(list, agentlessHealth(nid, name, reach))
			continue
		}
		item := map[string]any{
			"node_id":             nid,
			"name":                name,
			"agent_status":        agSt,
			"health_status":       hSt,
			"status":              hSt,
			"cpu_percent":         cpu,
			"mem_percent":         mem,
			"disk_percent":        disk,
			"load_avg_1":          l1,
			"uptime_seconds":      up,
			"reachability_status": reach,
			"services_status":     svcSt,
			"warp_status":         warpSt,
			"failure_cause":       cause,
		}
		if lastHB.Valid {
			item["last_heartbeat_at"] = lastHB.Time
		}
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		storageFailure(w)
		return
	}

	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"nodes": list, "items": list})
}

// A historical heartbeat or resource sample says nothing about an intentionally
// unmonitored agent. The external reachability check remains independent.
func agentlessHealth(id, name, reach string) map[string]any {
	return map[string]any{
		"node_id": id, "name": name, "management_mode": "agentless", "agent_status": "agentless",
		"health_status": "unknown", "status": "unknown", "reachability_status": reach,
	}
}

func (a *APIPlane) handleHealthNodeOne(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireAny(w, r, "health.view", "health.manage")
	if !ok {
		return
	}
	if _, code := a.verifyNodeAccess(r.Context(), op, r, nodeID); code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	var name, agSt, hSt, reach, svcSt, warpSt, cause, servicesJSON string
	var cpu, mem, disk, l1 float64
	var up int64
	var lastHB sql.NullTime
	err := a.db.QueryRowContext(r.Context(), `
		SELECT n.name, `+agentStatusSQL+`,
		       coalesce(w.health,ncs.health_status, n.health_status, 'unknown'),
		       coalesce(ncs.cpu_percent, 0), coalesce(ncs.mem_percent, 0), coalesce(ncs.disk_percent, 0),
		       coalesce(ncs.load_avg_1, 0), coalesce(ncs.uptime_seconds, 0),
		       coalesce(ncs.services_json::text, '{}'),
		       coalesce(ext.reachability_status, 'unknown'), coalesce(w.services,ext.services_status, 'unknown'),
		       coalesce(w.warp,ext.warp_status, 'unknown'), coalesce(w.incidents->0->>'title',ext.failure_cause, ''),
		       coalesce(a.last_heartbeat_at, ncs.last_heartbeat_at)
		FROM nodes n
		LEFT JOIN agents a ON a.node_id = n.id
		LEFT JOIN node_current_status ncs ON ncs.node_id = n.id
		LEFT JOIN health_node_status_ext ext ON ext.node_id = n.id `+a.workloadJoin(r.Context())+`
		WHERE n.id = $1`, nodeID,
	).Scan(&name, &agSt, &hSt, &cpu, &mem, &disk, &l1, &up, &servicesJSON, &reach, &svcSt, &warpSt, &cause, &lastHB)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "node not found"})
		return
	}
	if agSt == "agentless" {
		w.Header().Set("X-Axottle-Engine", "native-go")
		writeJSON(w, http.StatusOK, agentlessHealth(nodeID, name, reach))
		return
	}
	svcs := map[string]any{}
	_ = json.Unmarshal([]byte(servicesJSON), &svcs)
	out := map[string]any{
		"node_id":             nodeID,
		"name":                name,
		"agent_status":        agSt,
		"health_status":       hSt,
		"status":              hSt,
		"cpu_percent":         cpu,
		"mem_percent":         mem,
		"disk_percent":        disk,
		"load_avg_1":          l1,
		"uptime_seconds":      up,
		"services":            svcs,
		"reachability_status": reach,
		"services_status":     svcSt,
		"warp_status":         warpSt,
		"failure_cause":       cause,
	}
	if lastHB.Valid {
		out["last_heartbeat_at"] = lastHB.Time
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, out)
}

func (a *APIPlane) handleHealthConnectionUnits(w http.ResponseWriter, r *http.Request) {
	a.handleHealthConnectionUnitOne(w, r, "")
}

func (a *APIPlane) handleHealthConnectionUnitOne(w http.ResponseWriter, r *http.Request, unitID string) {
	op, ok := a.requireAny(w, r, "health.view", "health.manage")
	if !ok {
		return
	}
	pid, allowed := a.requireProject(w, r, op)
	if !allowed {
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `
 SELECT cb.id,cb.name,`+observedUnitSQL+`,coalesce(hus.components_json,'{}'),coalesce(hus.last_failure_cause,''),
 coalesce(hus.last_failure_message,''),coalesce(hus.failure_streak,0),hus.last_checked_at,
 stats.total,stats.online
 FROM connection_bundles cb LEFT JOIN health_unit_status hus ON hus.connection_unit_id=cb.id
 CROSS JOIN LATERAL (
 SELECT count(distinct c.node_id) AS total,count(distinct n.id) FILTER(WHERE a.status='online'
 AND a.last_heartbeat_at>=now()-interval '120 seconds' AND n.status<>'removed') AS online
 FROM node_config_contributions c JOIN nodes n ON n.id=c.node_id AND n.project_id=cb.project_id
 LEFT JOIN agents a ON a.node_id=n.id
 WHERE c.bundle_id=cb.id AND c.status='active' AND c.version_id=cb.active_version_id
 AND n.management_mode IS DISTINCT FROM 'agentless'
 ) stats
 WHERE cb.project_id=$1 AND ($2='' OR cb.id=$2) ORDER BY cb.name,cb.id`, pid, unitID)
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	list := make([]map[string]any, 0)
	for rows.Next() {
		var id, name, overall, cause, msg string
		var raw []byte
		var streak, nodes, online int
		var checked sql.NullTime
		if err := rows.Scan(&id, &name, &overall, &raw, &cause, &msg, &streak, &checked, &nodes, &online); err != nil {
			storageFailure(w)
			return
		}
		comp := map[string]any{}
		if json.Unmarshal(raw, &comp) != nil {
			storageFailure(w)
			return
		}
		var counts struct {
			Routes struct{ Total, Healthy, Critical, Degraded, Unknown int }
		}
		_ = json.Unmarshal(raw, &counts)
		routes := counts.Routes
		total := max(0, routes.Total)
		healthy, failed := 0, 0
		if overall != "unknown" {
			healthy = min(total, max(0, routes.Healthy))
			failed = min(total-healthy, max(0, routes.Critical+routes.Degraded))
		}
		row := map[string]any{"id": id, "connection_unit_id": id, "name": name, "overall_status": overall, "components": comp,
			"last_failure_cause": cause, "last_failure_message": msg, "failure_streak": streak,
			"nodes_total": nodes, "nodes_healthy": online, "routes_total": total, "routes_healthy": healthy, "routes_unknown": total - healthy - failed}
		if checked.Valid {
			row["last_checked_at"] = checked.Time
		}
		list = append(list, row)
	}
	if rows.Err() != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	if unitID != "" {
		if len(list) == 0 {
			writeJSON(w, 404, map[string]string{"error": "flow not found"})
			return
		}
		writeJSON(w, 200, list[0])
		return
	}
	writeJSON(w, 200, map[string]any{"units": list, "items": list, "rows": list})
}

func (a *APIPlane) handleListRemnawaveConnections(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("remnawave.view") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT id,xmin::text, name, api_url, CASE WHEN status='connected' AND last_test_at IS NULL AND last_sync_at IS NULL THEN 'pending' ELSE coalesce(status,'unknown') END, last_test_at, last_sync_at, created_at, coalesce(project_id,'')
		FROM remnawave_connections
		WHERE ($1 = '' OR project_id = $1)
		ORDER BY created_at ASC`, pid)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "connections unavailable"})
		return
	}
	defer rows.Close()
	list := make([]map[string]any, 0)
	for rows.Next() {
		var id, revision, name, apiURL, status, projID string
		var lastTest, lastSync sql.NullTime
		var created time.Time
		if err := rows.Scan(&id, &revision, &name, &apiURL, &status, &lastTest, &lastSync, &created, &projID); err != nil {
			rows.Close()
			storageFailure(w)
			return
		}
		item := map[string]any{
			"id":         id,
			"revision":   revision,
			"name":       name,
			"api_url":    apiURL,
			"status":     status,
			"project_id": projID,
			"created_at": created,
		}
		if lastTest.Valid {
			item["last_test_at"] = lastTest.Time
		}
		if lastSync.Valid {
			item["last_sync_at"] = lastSync.Time
		}
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		storageFailure(w)
		return
	}

	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"connections": list, "items": list, "can_manage": op.Can("remnawave.manage")})
}

func (a *APIPlane) handleGetRemnawaveConnection(w http.ResponseWriter, r *http.Request, connID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("remnawave.view") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	var name, apiURL, status, projID string
	var lastTest, lastSync sql.NullTime
	var created time.Time
	err := a.db.QueryRowContext(r.Context(), `
		SELECT name, api_url, CASE WHEN status='connected' AND last_test_at IS NULL AND last_sync_at IS NULL THEN 'pending' ELSE coalesce(status,'unknown') END, last_test_at, last_sync_at, created_at, coalesce(project_id,'')
		FROM remnawave_connections WHERE id = $1`, connID,
	).Scan(&name, &apiURL, &status, &lastTest, &lastSync, &created, &projID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "connection not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "connection lookup failed"})
		return
	}
	if !op.allowsResource(r, projID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	out := map[string]any{
		"id":         connID,
		"name":       name,
		"api_url":    apiURL,
		"status":     status,
		"project_id": projID,
		"created_at": created,
	}
	if lastTest.Valid {
		out["last_test_at"] = lastTest.Time
	}
	if lastSync.Valid {
		out["last_sync_at"] = lastSync.Time
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, out)
}

func (a *APIPlane) requireConnectionRead(w http.ResponseWriter, r *http.Request, id string) bool {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return false
	}
	if !op.Can("remnawave.view") {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return false
	}
	var projectID string
	if err := a.db.QueryRowContext(r.Context(), `SELECT coalesce(project_id,'') FROM remnawave_connections WHERE id=$1`, id).Scan(&projectID); err != nil || !op.allowsResource(r, projectID) {
		writeJSON(w, 404, map[string]string{"error": "connection unavailable"})
		return false
	}
	return true
}
func (a *APIPlane) handleRemnawaveRuntime(w http.ResponseWriter, r *http.Request, connID string) {
	if !a.requireConnectionRead(w, r, connID) {
		return
	}
	var execMode, st, composeFile, projDir, projName, pgCont, pgDB, pgUser, pgHost, dbSrc, appRaw, lastErr string
	var pgPort int
	var discAt sql.NullTime
	err := a.db.QueryRowContext(r.Context(), `
		SELECT coalesce(execution_mode,''), coalesce(status,'unknown'), coalesce(compose_file,''),
		       coalesce(project_dir,''), coalesce(project_name,''), coalesce(postgres_container,''),
		       coalesce(postgres_database,''), coalesce(postgres_username,''), coalesce(postgres_host,''),
		       coalesce(postgres_port,5432), coalesce(database_source_container,''),
		       coalesce(app_containers_json::text,'[]'), discovered_at, coalesce(last_error,'')
		FROM remnawave_runtimes WHERE connection_id = $1`, connID,
	).Scan(&execMode, &st, &composeFile, &projDir, &projName, &pgCont, &pgDB, &pgUser, &pgHost, &pgPort, &dbSrc, &appRaw, &discAt, &lastErr)
	w.Header().Set("X-Axottle-Engine", "native-go")
	if errors.Is(err, sql.ErrNoRows) {
		var status string
		if err = a.db.QueryRowContext(r.Context(), `SELECT CASE WHEN status='connected' AND last_test_at IS NULL AND last_sync_at IS NULL THEN 'pending' ELSE status END FROM remnawave_connections WHERE id=$1`, connID).Scan(&status); err != nil {
			storageFailure(w)
			return
		}
		writeJSON(w, 200, map[string]any{"connection_id": connID, "status": status, "execution_mode": "api", "app_containers": []any{}})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	apps := []any{}
	_ = json.Unmarshal([]byte(appRaw), &apps)
	out := map[string]any{
		"connection_id":             connID,
		"execution_mode":            execMode,
		"status":                    st,
		"compose_file":              composeFile,
		"project_dir":               projDir,
		"project_name":              projName,
		"postgres_container":        pgCont,
		"postgres_database":         pgDB,
		"postgres_username":         pgUser,
		"postgres_host":             pgHost,
		"postgres_port":             pgPort,
		"database_source_container": dbSrc,
		"app_containers":            apps,
		"last_error":                lastErr,
	}
	if discAt.Valid {
		out["discovered_at"] = discAt.Time
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *APIPlane) handleRemnawaveUserSync(w http.ResponseWriter, r *http.Request, connID string) {
	if !a.requireConnectionRead(w, r, connID) {
		return
	}
	var fullInt, actInt, totalUsers, activeUsers int
	var partialEn bool
	var totAt, actAt, listAt, attAt sql.NullTime
	var lastErr string
	err := a.db.QueryRowContext(r.Context(), `
		SELECT full_interval_hours, partial_enabled, active_interval_hours,
		       total_users, active_users, total_synced_at, active_synced_at,
		       list_synced_at, coalesce(last_error,''), last_attempt_at
		FROM remnawave_user_sync WHERE connection_id = $1`, connID,
	).Scan(&fullInt, &partialEn, &actInt, &totalUsers, &activeUsers, &totAt, &actAt, &listAt, &lastErr, &attAt)
	if err != nil {
		if err != sql.ErrNoRows {
			storageFailure(w)
			return
		}
		if err = a.db.QueryRowContext(r.Context(), `SELECT count(*) FROM remnawave_users_snapshot WHERE connection_id = $1`, connID).Scan(&totalUsers); err != nil {
			storageFailure(w)
			return
		}
		w.Header().Set("X-Axottle-Engine", "native-go")
		writeJSON(w, http.StatusOK, map[string]any{
			"connection_id": connID,
			"total_users":   totalUsers,
			"users_count":   totalUsers,
			"active_users":  0,
			"status":        "idle",
		})
		return
	}
	out := map[string]any{
		"connection_id":         connID,
		"full_interval_hours":   fullInt,
		"partial_enabled":       partialEn,
		"active_interval_hours": actInt,
		"total_users":           totalUsers,
		"users_count":           totalUsers,
		"active_users":          activeUsers,
		"last_error":            lastErr,
		"status":                "idle",
	}
	if totAt.Valid {
		out["total_synced_at"] = totAt.Time
	}
	if actAt.Valid {
		out["active_synced_at"] = actAt.Time
	}
	if listAt.Valid {
		out["list_synced_at"] = listAt.Time
	}
	if attAt.Valid {
		out["last_attempt_at"] = attAt.Time
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, out)
}
