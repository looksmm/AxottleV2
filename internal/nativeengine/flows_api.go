package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/flowstore"
	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

func (a *APIPlane) handleFlows(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	switch {
	case p == "/api/v1/connection-units/verification" && (r.Method == http.MethodGet || r.Method == http.MethodPost):
		a.handleFlowReadiness(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/connection-units":
		a.handleListFlows(w, r)
		return true
	case r.Method == http.MethodPost && p == "/api/v1/connection-units":
		a.handleCreateFlow(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/connection-units/node-occupancies":
		a.handleNodeOccupancies(w, r)
		return true
	}

	rest, ok := strings.CutPrefix(p, "/api/v1/connection-units/")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || !agentIDPattern.MatchString(parts[0]) {
		return false
	}
	if !a.HasEngine && len(parts) > 1 && (parts[0] == "haproxy-park" || parts[0] == "proxy-park" || parts[0] == "resource-park") {
		a.flowPark(w, r, parts)
		return true
	}
	flowID := parts[0]
	if len(parts) >= 2 && parts[1] == "xray-json" && !a.HasEngine {
		a.flowPoint(w, r, append([]string{flowID}, parts[2:]...))
		return true
	}
	if len(parts) == 2 {
		switch parts[1] {
		case "compile", "compile-plan", "apply", "resources", "delivery":
			if a.HasEngine {
				return false
			}
			a.flowOperation(w, r, flowID, parts[1])
			return true
		}
	}
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		a.handleGetFlow(w, r, flowID)
		return true
	case len(parts) == 1 && (r.Method == http.MethodPatch || r.Method == http.MethodPut):
		a.handleUpdateFlow(w, r, flowID)
		return true
	case len(parts) == 2 && parts[1] == "delete-preview" && r.Method == http.MethodGet, len(parts) == 1 && r.Method == http.MethodDelete:
		a.handleDeleteFlow(w, r, flowID)
		return true
	case len(parts) == 2 && parts[1] == "ipv6-cascades" && r.Method == http.MethodGet:
		a.handleGetFlowIPv6Cascades(w, r, flowID)
		return true
	case len(parts) == 2 && parts[1] == "ipv6-cascades" && r.Method == http.MethodPut:
		a.handleUpdateFlowIPv6Cascades(w, r, flowID)
		return true
	case len(parts) == 2 && parts[1] == "configurator" && (r.Method == http.MethodGet || r.Method == http.MethodPut):
		a.HandleFlowConfigurator(w, r, flowID)
		return true
	case len(parts) == 2 && parts[1] == "graph" && r.Method == http.MethodGet:
		a.handleGetFlowGraph(w, r, flowID)
		return true
	case len(parts) == 2 && parts[1] == "graph" && r.Method == http.MethodPut:
		a.handlePutFlowGraph(w, r, flowID)
		return true
	case len(parts) == 2 && parts[1] == "versions" && r.Method == http.MethodGet:
		a.handleListFlowVersions(w, r, flowID)
		return true
	case len(parts) == 3 && parts[1] == "versions" && agentIDPattern.MatchString(parts[2]) && r.Method == http.MethodGet:
		a.handleGetFlowVersion(w, r, flowID, parts[2])
		return true
	}
	return false
}

var flowSelect = `SELECT cb.id,cb.name, coalesce(cb.display_name,''), coalesce(cb.description,''), coalesce(cb.server_description,''),
		       coalesce(cb.status,'draft'), coalesce(cb.work_state,'draft_saved'), coalesce(cb.mode,'standalone'),
		       coalesce(cb.ownership,'managed_by_flow_builder'),
		       coalesce(cb.active_version_id,''), coalesce(cb.draft_version_id,''),
		       coalesce(cb.internal_squad_id,''), coalesce(cb.project_id,''),
		       coalesce(metadata_json::text,'{}'), coalesce(balancer_settings_json::text,'{}'),
		       cb.created_at,cb.updated_at
		,coalesce(nodes.count,0),coalesce(applied.count,0),coalesce(h.overall_status,''),h.last_checked_at,
 applied.since,` + strings.ReplaceAll(sampleTTLSQL, "hus.", "h.") + `,coalesce(h.components_json->>'active_revision',''),coalesce(o.plan_id,''),coalesce(o.revision,'')
 FROM connection_bundles cb
 LEFT JOIN (SELECT bundle_id,count(DISTINCT node_id) AS count FROM connection_bundle_nodes GROUP BY bundle_id) nodes ON nodes.bundle_id=cb.id
 LEFT JOIN (SELECT bundle_id,count(DISTINCT node_id) AS count,max(applied_at) AS since FROM node_config_contributions WHERE status='active' GROUP BY bundle_id) applied ON applied.bundle_id=cb.id
 LEFT JOIN health_unit_status h ON h.connection_unit_id=cb.id
 LEFT JOIN core_flow_apply_operations o ON o.flow_id=cb.id AND o.project_id=cb.project_id AND o.status='reconciliation_required' `

func (a *APIPlane) loadFlowDoc(ctx context.Context, flowID string) (map[string]any, string, error) {
	return scanFlow(a.db.QueryRowContext(ctx, flowSelect+"WHERE cb.id=$1", flowID))
}
func scanFlow(row taskScanner) (map[string]any, string, error) {
	var name, displayName, desc, serverDesc, status, workState, mode, ownership string
	var activeVer, draftVer, squadID, projID, metaRaw, balRaw string
	var created, updated time.Time
	var flowID, observedStatus, observedVersion, pending, pendingRevision string
	var nodeCount, appliedNodes, ttl int
	var husChecked, since sql.NullTime
	err := row.Scan(&flowID, &name, &displayName, &desc, &serverDesc, &status, &workState, &mode, &ownership,
		&activeVer, &draftVer, &squadID, &projID, &metaRaw, &balRaw, &created, &updated, &nodeCount, &appliedNodes, &observedStatus, &husChecked, &since, &ttl, &observedVersion, &pending, &pendingRevision,
	)
	if err != nil {
		return nil, "", err
	}
	meta := map[string]any{}
	bal := map[string]any{}
	_ = json.Unmarshal([]byte(metaRaw), &meta)
	_ = json.Unmarshal([]byte(balRaw), &bal)

	if nodeCount == 0 {
		nodeCount = appliedNodes
	}
	state, routesOK := flowState(status, workState, activeVer, draftVer, pending, pendingRevision, observedStatus, observedVersion, husChecked, since, time.Duration(ttl)*time.Second)
	return map[string]any{
		"id":                 flowID,
		"name":               name,
		"display_name":       displayName,
		"description":        desc,
		"server_description": serverDesc,
		"status":             status,
		"work_state":         workState,
		"mode":               mode,
		"ownership":          ownership,
		"active_version_id":  activeVer,
		"draft_version_id":   draftVer,
		"internal_squad_id":  squadID,
		"project_id":         projID,
		"metadata":           meta,
		"balancer_settings":  bal,
		"node_count":         nodeCount,
		"nodes_count":        nodeCount,
		"applied_nodes":      appliedNodes,
		"routes_healthy":     routesOK,
		"state":              state,
		"created_at":         created,
		"updated_at":         updated,
	}, projID, nil
}

func (a *APIPlane) handleListFlows(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.view") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	rows, err := a.db.QueryContext(r.Context(), flowSelect+"WHERE ($1='' OR cb.project_id=$1) ORDER BY cb.created_at DESC,cb.id", pid)
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	list := make([]map[string]any, 0)
	for rows.Next() {
		doc, _, err := scanFlow(rows)
		if err != nil {
			storageFailure(w)
			return
		}
		list = append(list, doc)
	}
	if rows.Err() != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{
		"connection_units": list,
		"units":            list,
		"items":            list,
		"count":            len(list),
	})
}

func (a *APIPlane) handleGetFlow(w http.ResponseWriter, r *http.Request, flowID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.view") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	doc, projID, err := a.loadFlowDoc(r.Context(), flowID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "flow not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "flow lookup failed"})
		return
	}
	if !op.allowsResource(r, projID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, doc)
}

func (a *APIPlane) handleCreateFlow(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.edit") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed || pid == "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project required"})
		return
	}
	var req struct {
		Name              string         `json:"name"`
		DisplayName       string         `json:"display_name"`
		Description       string         `json:"description"`
		ServerDescription string         `json:"server_description"`
		Mode              string         `json:"mode"`
		InternalSquadID   string         `json:"internal_squad_id"`
		GatewayLabel      string         `json:"gateway_label"`
		GatewayVisibility string         `json:"gateway_visibility"`
		BalancerSettings  map[string]any `json:"balancer_settings"`
	}
	if err := decodeJSONLimit(r, &req, 64<<10); err != nil || !validPoolName(strings.TrimSpace(req.Name)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "flow name is required"})
		return
	}
	mode := strings.TrimSpace(req.Mode)
	if mode != "balanced" {
		mode = "standalone"
	}
	flowID := randomHex(16)
	verID := randomHex(16)
	graphID := randomHex(16)
	gwID := randomHex(16)
	inetID := randomHex(16)
	balBytes := flowconfig.BalancerJSON(req.BalancerSettings, true)
	display := strings.TrimSpace(req.DisplayName)
	if display == "" {
		display = strings.TrimSpace(req.Name)
	}

	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO connection_bundles (
			id, name, display_name, description, server_description, status, work_state, mode,
			ownership, internal_squad_id, balancer_settings_json, created_by, project_id, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, 'draft', 'draft_saved', $6, 'managed_by_flow_builder', NULLIF($7,''), $8::jsonb, $9, $10, now(), now())`,
		flowID, strings.TrimSpace(req.Name), display, req.Description, req.ServerDescription,
		mode, req.InternalSquadID, string(balBytes), op.Username, pid,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create flow"})
		return
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO connection_bundle_versions (id, bundle_id, version_number, version_type, status, graph_snapshot_json, normalized_model_json, created_by, created_at)
		VALUES ($1, $2, 1, 'draft', 'draft', '{}'::jsonb, '{}'::jsonb, $3, now())`,
		verID, flowID, op.Username,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create draft version"})
		return
	}
	if _, err = tx.ExecContext(ctx, `UPDATE connection_bundles SET draft_version_id = $2 WHERE id = $1`, flowID, verID); err != nil {
		storageFailure(w)
		return
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO flow_graphs (id, bundle_id, version_id, status, layout_json, created_at, updated_at)
		VALUES ($1, $2, $3, 'draft', '{}'::jsonb, now(), now())`, graphID, flowID, verID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create graph"})
		return
	}
	gwLabel := strings.TrimSpace(req.GatewayLabel)
	if gwLabel == "" {
		gwLabel = strings.TrimSpace(req.Name)
	}
	gwVis := strings.TrimSpace(req.GatewayVisibility)
	if gwVis != "hidden" && gwVis != "internal" {
		gwVis = "visible"
	}
	gwData, _ := json.Marshal(map[string]any{"name": gwLabel, "mode": mode, "role": "gateway_root", "visibility": gwVis, "protocol_template": "vless_reality_vision"})
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO flow_blocks (id, bundle_id, graph_id, type, position_x, position_y, data_json, status, created_at, updated_at)
		VALUES ($1, $2, $3, 'gateway_root', 80, 260, $4::jsonb, 'ok', now(), now()),
		       ($5, $2, $3, 'internet', 860, 260, '{"name":"Интернет","domainStrategy":"ForceIPv4"}'::jsonb, 'ok', now(), now())`,
		gwID, flowID, graphID, string(gwData), inetID,
	); err != nil {
		storageFailure(w)
		return
	}
	if err := tx.Commit(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to commit flow"})
		return
	}
	doc, _, err := a.loadFlowDoc(ctx, flowID)
	if err != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusCreated, doc)
}

func (a *APIPlane) handleUpdateFlow(w http.ResponseWriter, r *http.Request, flowID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.edit") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	_, projID, err := a.loadFlowDoc(r.Context(), flowID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "flow not found"})
		return
	}
	if !op.allowsResource(r, projID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	var body map[string]any
	if err := decodeJSONLimit(r, &body, 64<<10); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if hasKey(body, "name") && !validPoolName(strField(body, "name")) {
		writeJSON(w, 400, map[string]string{"error": "invalid name", "code": "flow.name_invalid"})
		return
	}
	// Older editors do not send a timestamp. A list action always pins the version
	// that was actually displayed, including concurrent edits to the graph.
	var expected *time.Time
	if hasKey(body, "expected_updated_at") {
		v, err := time.Parse(time.RFC3339Nano, strField(body, "expected_updated_at"))
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": "invalid timestamp"})
			return
		}
		expected = &v
	}
	var transport *flowconfig.XHTTP
	if raw, present := body["xhttp"]; present {
		data, err := json.Marshal(raw)
		d := json.NewDecoder(strings.NewReader(string(data)))
		d.DisallowUnknownFields()
		if err != nil || expected == nil || d.Decode(&transport) != nil || transport == nil || !transport.Managed || !transport.Valid() {
			writeJSON(w, http.StatusBadRequest, map[string]string{"code": "flow.xhttp_invalid", "error": "Проверьте параметры XHTTP и версию Flow."})
			return
		}
		if err := a.ensureConfiguratorTable(r.Context()); err != nil {
			storageFailure(w)
			return
		}
	}
	var balRaw string
	if b, ok := body["balancer_settings"].(map[string]any); ok {
		balRaw = string(flowconfig.BalancerJSON(b, false))
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `
    WITH prior AS (
      SELECT id, (
        ($9 IN ('standalone','balanced') AND mode IS DISTINCT FROM $9)
        OR ($10 AND nullif(internal_squad_id,'') IS DISTINCT FROM nullif($11,''))
        OR ($12 <> '' AND balancer_settings_json IS DISTINCT FROM nullif($12,'')::jsonb)
      ) AS changed
      FROM connection_bundles
      WHERE id=$1 AND project_id=$13 AND ($14::timestamptz IS NULL OR updated_at=$14)
      FOR UPDATE
    )
    UPDATE connection_bundles b
    SET name = CASE WHEN $2 <> '' THEN $2 ELSE name END,
		    display_name = CASE WHEN $3 THEN $4 ELSE display_name END,
		    description = CASE WHEN $5 THEN $6 ELSE description END,
		    server_description = CASE WHEN $7 THEN $8 ELSE server_description END,
		    mode = CASE WHEN $9 IN ('standalone','balanced') THEN $9 ELSE mode END,
		    internal_squad_id = CASE WHEN $10 THEN NULLIF($11,'') ELSE internal_squad_id END,
		    status = CASE WHEN status='applied' AND prior.changed THEN 'ready_to_apply' ELSE status END,
		    work_state = CASE WHEN work_state='applied' AND prior.changed THEN 'dirty' ELSE work_state END,
		    balancer_settings_json = CASE WHEN $12 <> '' THEN $12::jsonb ELSE balancer_settings_json END,
		    updated_at = greatest(clock_timestamp(),updated_at+interval '1 microsecond')
		FROM prior WHERE b.id=prior.id`,
		flowID,
		strField(body, "name"),
		hasKey(body, "display_name"), strField(body, "display_name"),
		hasKey(body, "description"), strField(body, "description"),
		hasKey(body, "server_description"), strField(body, "server_description"),
		strField(body, "mode"),
		hasKey(body, "internal_squad_id"), strField(body, "internal_squad_id"),
		balRaw, projID, expected,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to update flow"})
		return
	}
	if rows, _ := res.RowsAffected(); rows != 1 {
		writeJSON(w, 409, map[string]string{"code": "flow.changed", "error": "flow changed"})
		return
	}
	if transport != nil {
		if err := flowstore.SaveXHTTPLocked(ctx, tx, flowID, *transport); err != nil {
			storageFailure(w)
			return
		}
	}
	doc, _, err := scanFlow(tx.QueryRowContext(ctx, flowSelect+"WHERE cb.id=$1", flowID))
	if err != nil || tx.Commit() != nil {
		storageFailure(w)
		return
	}
	if transport != nil {
		doc["xhttp"] = transport
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, 200, doc)
}

func (a *APIPlane) handleDeleteFlow(w http.ResponseWriter, r *http.Request, flowID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.delete") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	_, projID, err := a.loadFlowDoc(r.Context(), flowID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "flow not found"})
		return
	}
	if !op.allowsResource(r, projID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	if a.FlowRemoval == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "flow removal unavailable"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Axottle-Engine", "native-go")
	a.FlowRemoval(w, r, projID, flowID, op.Username, op.Can("connection_units.apply"))
}

func (a *APIPlane) handleGetFlowGraph(w http.ResponseWriter, r *http.Request, flowID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.view") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	_, projID, err := a.loadFlowDoc(r.Context(), flowID)
	if err == sql.ErrNoRows {
		writeJSON(w, 404, map[string]string{"error": "flow not found"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	if !op.allowsResource(r, projID) {
		writeJSON(w, 403, map[string]string{"error": "project access denied"})
		return
	}
	ctx := r.Context()

	if err := a.ensureConfiguratorTable(ctx); err != nil {
		storageFailure(w)
		return
	}
	tx, err := a.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "graph unavailable"})
		return
	}
	defer tx.Rollback()
	respondDraft(ctx, tx, w, projID, flowID)
}

// Both reads and writes return the graph and its parent revision from a single
// snapshot. Re-reading after commit could acknowledge another editor's changes.
func respondDraft(ctx context.Context, tx *sql.Tx, w http.ResponseWriter, projID, flowID string) {
	var graphID, verID, status, layoutRaw string
	var updated, flowUpdated time.Time
	err := tx.QueryRowContext(ctx, `
		SELECT g.id,g.version_id,coalesce(g.status,'draft'),coalesce(g.layout_json::text,'{}'),g.updated_at,b.updated_at
 FROM flow_graphs g JOIN connection_bundles b ON b.id=g.bundle_id AND b.draft_version_id=g.version_id
 WHERE b.id=$1 AND b.project_id=$2 ORDER BY g.updated_at DESC LIMIT 1`, flowID, projID).Scan(&graphID, &verID, &status, &layoutRaw, &updated, &flowUpdated)
	if err == sql.ErrNoRows {
		writeJSON(w, 404, map[string]string{"error": "draft graph not found"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	blocks, edges, err := flowstore.ReadGraph(ctx, tx, flowID, graphID)
	if err != nil {
		storageFailure(w)
		return
	}
	legacy, err := flowstore.DraftLegacy(ctx, tx, flowID)
	if err != nil {
		storageFailure(w)
		return
	}
	if legacy != "" {
		opts, err := tcprelaystore.Available(ctx, tx, projID)
		if err != nil {
			storageFailure(w)
			return
		}
		blocks, edges, err = flowconfig.ProjectRelays(flowID, blocks, edges, legacy, opts)
		if err != nil {
			storageFailure(w)
			return
		}
	}
	layout := map[string]any{}
	if json.Unmarshal([]byte(layoutRaw), &layout) != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	if err := tx.Commit(); err != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Graph-Stamp", graphID+"@"+updated.Format(time.RFC3339Nano))
	writeJSON(w, http.StatusOK, map[string]any{
		"id":              graphID,
		"bundle_id":       flowID,
		"version_id":      verID,
		"status":          status,
		"updated_at":      updated,
		"flow_updated_at": flowUpdated,
		"layout":          layout,
		"blocks":          blocks,
		"edges":           edges,
	})
}

func (a *APIPlane) handlePutFlowGraph(w http.ResponseWriter, r *http.Request, flowID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.edit") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	_, projID, err := a.loadFlowDoc(r.Context(), flowID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "flow not found"})
		return
	}
	if !op.allowsResource(r, projID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	var req struct {
		Layout     map[string]any          `json:"layout"`
		Blocks     []flowconfig.GraphBlock `json:"blocks"`
		Edges      []flowconfig.GraphEdge  `json:"edges"`
		RelayGraph int                     `json:"relay_graph_version,omitempty"`
		Expected   *time.Time              `json:"expected_flow_updated_at,omitempty"`
	}
	if err := decodeJSONLimit(r, &req, 4<<20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid graph payload"})
		return
	}

	ctx := r.Context()
	if err := a.ensureConfiguratorTable(ctx); err != nil {
		storageFailure(w)
		return
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	defer func() { _ = tx.Rollback() }()

	stamp := r.Header.Get("X-Axottle-Graph-Stamp")
	if stamp == "" {
		writeJSON(w, http.StatusPreconditionRequired, map[string]string{"error": "read the graph before saving"})
		return
	}
	var graphID, draftVer string
	var updated, flowUpdated time.Time
	err = tx.QueryRowContext(ctx, `SELECT g.id, coalesce(b.draft_version_id,''), g.updated_at,b.updated_at
		FROM connection_bundles b JOIN flow_graphs g ON g.bundle_id=b.id
		WHERE b.id=$1 AND b.project_id=$2 AND g.version_id=b.draft_version_id AND g.version_id IS DISTINCT FROM b.active_version_id
		ORDER BY g.updated_at DESC LIMIT 1 FOR UPDATE OF b,g`, flowID, projID).Scan(&graphID, &draftVer, &updated, &flowUpdated)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "draft unavailable, reload the graph"})
		return
	}
	if req.Expected != nil && !req.Expected.Equal(flowUpdated) {
		writeJSON(w, 409, map[string]string{"code": "flow.changed", "error": "Параметры Flow изменились. Обновите схему перед сохранением."})
		return
	}
	req.Expected = nil // A write precondition is not part of the stored graph.
	id, version, _ := strings.Cut(stamp, "@")
	base, err := time.Parse(time.RFC3339Nano, version)
	if id != graphID || err != nil || !base.Equal(updated) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "graph changed, reload before saving"})
		return
	}

	// An older canvas treats unknown nodes as gateways. Never let it erase
	// an existing relay or silently turn a legacy binding into a direct route.
	legacy, err := flowstore.DraftLegacy(ctx, tx, flowID)
	if err != nil {
		storageFailure(w)
		return
	}
	var hadRelay bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM flow_blocks WHERE graph_id=$1 AND type='tcp_relay')`, graphID).Scan(&hadRelay); err != nil {
		storageFailure(w)
		return
	}
	if (hadRelay || legacy != "") && req.RelayGraph != 1 && !flowconfig.HasRelay(req.Blocks) {
		writeJSON(w, 409, map[string]string{"error": "Обновите редактор перед удалением ретранслятора."})
		return
	}
	if legacy != "" {
		if _, err = tx.ExecContext(ctx, `UPDATE axottle_flow_configurator SET tcp_relays='',updated_at=now() WHERE bundle_id=$1`, flowID); err != nil {
			storageFailure(w)
			return
		}
	}
	if err = normalizeGraph(req.Blocks, req.Edges); err != nil {
		writeJSON(w, 400, map[string]string{"code": "flow.invalid_graph", "error": err.Error()})
		return
	}
	if req.Layout == nil {
		req.Layout = map[string]any{}
	}
	layoutBytes, _ := json.Marshal(req.Layout)
	if len(layoutBytes) == 0 || string(layoutBytes) == "null" {
		layoutBytes = []byte("{}")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE flow_graphs SET layout_json = $2::jsonb, updated_at = greatest(clock_timestamp(),updated_at+interval '1 microsecond') WHERE id = $1`, graphID, string(layoutBytes)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to update graph"})
		return
	}
	if err = replaceDraft(ctx, tx, projID, flowID, graphID, req.Blocks, req.Edges); err != nil {
		if errors.Is(err, errFlowPointMissing) {
			writeJSON(w, 409, map[string]string{"error": err.Error(), "code": "pool.missing"})
		} else if errors.Is(err, errFlowSubscriptionNode) {
			writeJSON(w, 400, map[string]string{"error": err.Error(), "code": "flow.subscription_node"})
		} else {
			storageFailure(w)
		}
		return
	}
	if draftVer != "" {
		snapBytes, _ := json.Marshal(req)
		res, e := tx.ExecContext(ctx, `UPDATE connection_bundle_versions SET graph_snapshot_json = $2::jsonb WHERE id = $1 AND bundle_id=$3`, draftVer, string(snapBytes), flowID)
		if e != nil {
			storageFailure(w)
			return
		}
		if count, e := res.RowsAffected(); e != nil || count != 1 {
			storageFailure(w)
			return
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE connection_bundles SET
 status = CASE WHEN coalesce(active_version_id,'')<>'' THEN 'ready_to_apply' ELSE 'draft' END,
 work_state=CASE WHEN coalesce(active_version_id,'')<>'' OR work_state='applied' THEN 'dirty' ELSE work_state END,
 updated_at=greatest(clock_timestamp(),updated_at+interval '1 microsecond') WHERE id=$1`, flowID); err != nil {
		storageFailure(w)
		return
	}
	respondDraft(ctx, tx, w, projID, flowID)
}

func (a *APIPlane) handleListFlowVersions(w http.ResponseWriter, r *http.Request, flowID string) {
	op, ok := a.requireAny(w, r, "connection_units.view", "connection_units.edit")
	if !ok {
		return
	}
	_, projID, err := a.loadFlowDoc(r.Context(), flowID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			storageFailure(w)
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "flow not found"})
		return
	}
	if !op.allowsResource(r, projID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT id, version_number, coalesce(version_type,''), coalesce(status,''),
		       coalesce(compile_plan_id,''), applied_at, coalesce(created_by,'admin'),
		       coalesce(message,''), created_at
		FROM connection_bundle_versions WHERE bundle_id = $1 ORDER BY version_number DESC LIMIT 50`, flowID)
	list := make([]map[string]any, 0)
	if err != nil {
		storageFailure(w)
		return
	} else {
		for rows.Next() {
			var id, vtype, st, planID, createdBy, msg string
			var vnum int
			var appliedAt sql.NullTime
			var created time.Time
			if err := rows.Scan(&id, &vnum, &vtype, &st, &planID, &appliedAt, &createdBy, &msg, &created); err != nil {
				rows.Close()
				storageFailure(w)
				return
			}
			item := map[string]any{
				"id": id, "bundle_id": flowID, "version_number": vnum, "version_type": vtype,
				"status": st, "compile_plan_id": planID, "created_by": createdBy, "message": msg, "created_at": created,
			}
			if appliedAt.Valid {
				item["applied_at"] = appliedAt.Time
			}
			list = append(list, item)
		}
		if err := rows.Err(); err != nil {
			storageFailure(w)
			return
		}

		_ = rows.Close()
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"versions": list, "items": list})
}

func (a *APIPlane) handleGetFlowVersion(w http.ResponseWriter, r *http.Request, flowID, verID string) {
	op, ok := a.requireAny(w, r, "connection_units.view", "connection_units.edit")
	if !ok {
		return
	}
	_, projID, err := a.loadFlowDoc(r.Context(), flowID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			storageFailure(w)
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "flow not found"})
		return
	}
	if !op.allowsResource(r, projID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	var vnum int
	var vtype, st, planID, createdBy, msg, snapRaw, normRaw string
	var appliedAt sql.NullTime
	var created time.Time
	err = a.db.QueryRowContext(r.Context(), `
		SELECT version_number, coalesce(version_type,''), coalesce(status,''),
		       coalesce(compile_plan_id,''), applied_at, coalesce(created_by,'admin'),
		       coalesce(message,''), coalesce(graph_snapshot_json::text,'{}'),
		       coalesce(normalized_model_json::text,'{}'), created_at
		FROM connection_bundle_versions WHERE id = $1 AND bundle_id = $2`, verID, flowID,
	).Scan(&vnum, &vtype, &st, &planID, &appliedAt, &createdBy, &msg, &snapRaw, &normRaw, &created)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "version not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "version lookup failed"})
		return
	}
	snap := map[string]any{}
	norm := map[string]any{}
	_ = json.Unmarshal([]byte(snapRaw), &snap)
	_ = json.Unmarshal([]byte(normRaw), &norm)
	out := map[string]any{
		"id":               verID,
		"bundle_id":        flowID,
		"version_number":   vnum,
		"version_type":     vtype,
		"status":           st,
		"compile_plan_id":  planID,
		"created_by":       createdBy,
		"message":          msg,
		"graph_snapshot":   snap,
		"normalized_model": norm,
		"created_at":       created,
	}
	if appliedAt.Valid {
		out["applied_at"] = appliedAt.Time
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, out)
}

func (a *APIPlane) handleNodeOccupancies(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireAny(w, r, "connection_units.view", "connection_units.edit")
	if !ok {
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT c.node_id, c.bundle_id, cb.name, c.profile_role, coalesce(c.inbound_tags_json::text,'[]'), c.status
		FROM node_config_contributions c
		JOIN connection_bundles cb ON cb.id = c.bundle_id
		WHERE c.status = 'active' AND ($1 = '' OR cb.project_id = $1)
		ORDER BY c.node_id, cb.name`, pid)
	list := make([]map[string]any, 0)
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var nid, bid, bname, role, tagsRaw, st string
		if rows.Scan(&nid, &bid, &bname, &role, &tagsRaw, &st) != nil {
			storageFailure(w)
			return
		}
		tags := []any{}
		_ = json.Unmarshal([]byte(tagsRaw), &tags)
		list = append(list, map[string]any{"node_id": nid, "connection_unit_id": bid, "bundle_id": bid, "flow_name": bname, "profile_role": role, "inbound_tags": tags, "status": st})
	}
	if rows.Err() != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"occupancies": list, "items": list})
}
