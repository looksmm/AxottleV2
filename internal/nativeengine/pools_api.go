package nativeengine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

// --- Node Groups (Transit Pools) ---

// Only current graphs reserve a point. Old versions may outlive it.
// Include the applied snapshot even after removal from a draft.
const poolReferences = `
 SELECT b.id AS bundle_id,btrim(f.data_json->>'node_group_id') AS gid,b.project_id,
 CASE WHEN g.version_id=b.active_version_id THEN 'active' ELSE 'draft' END AS source,
 coalesce(g.version_id,b.draft_version_id,'') AS version_id
 FROM flow_blocks f JOIN flow_graphs g ON g.id=f.graph_id
 JOIN connection_bundles b ON b.id=f.bundle_id
 WHERE f.data_json ? 'node_group_id' AND (g.version_id IS NULL OR g.version_id IN (b.active_version_id,b.draft_version_id))
 UNION ALL
 SELECT b.id,btrim(x#>>'{data,node_group_id}'),b.project_id,
 CASE WHEN v.id=b.active_version_id THEN 'active' ELSE 'draft' END,v.id FROM connection_bundles b
 JOIN connection_bundle_versions v ON v.bundle_id=b.id AND v.id IN (b.active_version_id,b.draft_version_id)
 CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(v.graph_snapshot_json->'blocks')='array'
 THEN v.graph_snapshot_json->'blocks' ELSE '[]'::jsonb END) x
 UNION ALL
 SELECT flow_id,btrim(x#>>'{data,node_group_id}'),o.project_id,'pending','' FROM core_flow_apply_operations o
 CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(o.source_graph->'blocks')='array'
 THEN o.source_graph->'blocks' ELSE '[]'::jsonb END) x WHERE o.status='reconciliation_required'`

const poolColumns = `SELECT g.id,g.name,coalesce(g.description,''),coalesce(g.type,'logical'),coalesce(g.policy_json::text,'{}'),coalesce(g.graph_json::text,'{}'),coalesce(g.project_id,''),g.created_at,g.updated_at,
 coalesce(m.items,'[]'::jsonb),coalesce(m.eligible,0),coalesce(m.healthy,0),coalesce(usage.count,0),
 (SELECT count(*) FROM flow_balancers b WHERE b.node_group_id=g.id)`

const poolTables = `
 FROM node_groups g
 LEFT JOIN (
 SELECT m.group_id,jsonb_agg(jsonb_build_object('node_id',m.node_id,'enabled',m.enabled,'drained',m.drained,'priority',m.priority,'weight',m.weight,'node_name',coalesce(n.name,''),'ip',coalesce(n.ip,''),'domain',coalesce(n.domain,''),'agent_status',CASE WHEN n.management_mode='agentless' THEN 'agentless' ELSE coalesce(a.status,'offline') END) ORDER BY m.priority,n.name,m.node_id) AS items,
 count(*) FILTER(WHERE m.enabled AND NOT m.drained) AS eligible,count(*) FILTER(WHERE m.enabled AND NOT m.drained AND n.management_mode IS DISTINCT FROM 'agentless' AND a.status='online') AS healthy
 FROM node_group_members m LEFT JOIN nodes n ON n.id=m.node_id LEFT JOIN LATERAL (
     SELECT ` + agentStatusSQL + ` AS status FROM agents a
     WHERE a.node_id=m.node_id AND a.role='node' ORDER BY a.last_heartbeat_at DESC NULLS LAST,a.created_at DESC,a.id LIMIT 1
 ) a ON true GROUP BY m.group_id
 ) m ON m.group_id=g.id
`
const poolSelect = poolColumns + poolTables + ` LEFT JOIN (SELECT gid,count(DISTINCT bundle_id) AS count FROM (` + poolReferences + `) refs GROUP BY gid) usage ON usage.gid=g.id `

// Read both directions of the directory in bulk. An applied pool remains in
// use even if the draft has already replaced it. Pending recovery operations
// also prevent deletion but are not part of the published route.
const poolDirectorySelect = poolColumns + `,coalesce(usage.links,'[]'::jsonb)` + poolTables + `
 LEFT JOIN (
 SELECT gid,count(DISTINCT bundle_id) AS count,
 jsonb_agg(jsonb_build_object('flow_id',bundle_id,'source',source,'version_id',version_id)
 ORDER BY bundle_id,source,version_id) AS links
 FROM (SELECT DISTINCT gid,bundle_id,source,version_id FROM (` + poolReferences + `) refs
 WHERE project_id=$1 AND gid<>'') scoped GROUP BY gid
 ) usage ON usage.gid=g.id `

func (a *APIPlane) loadNodeGroupDoc(ctx context.Context, gid string) (map[string]any, string, error) {
	return scanPool(a.db.QueryRowContext(ctx, poolSelect+"WHERE g.id=$1", gid))
}
func scanPool(row taskScanner) (map[string]any, string, error) {
	return scanPoolView(row, false)
}

func scanPoolView(row taskScanner, directory bool) (map[string]any, string, error) {
	var gid, name, desc, typ, polRaw, graphRaw, projID string
	var created, updated time.Time
	var membersRaw []byte
	var eligibleCount, healthyCount, usageCount, balancers int
	var links json.RawMessage
	fields := []any{&gid, &name, &desc, &typ, &polRaw, &graphRaw, &projID, &created, &updated, &membersRaw, &eligibleCount, &healthyCount, &usageCount, &balancers}
	if directory {
		fields = append(fields, &links)
	}
	err := row.Scan(fields...)
	if err != nil {
		return nil, "", err
	}
	policy := map[string]any{}
	if err := json.Unmarshal([]byte(polRaw), &policy); err != nil {
		return nil, "", err
	}
	graph := map[string]any{"blocks": []any{}, "edges": []any{}, "layout": map[string]any{}}
	if !directory && graphRaw != "{}" {
		if err := json.Unmarshal([]byte(graphRaw), &graph); err != nil {
			return nil, "", err
		}
	}
	var members []map[string]any
	if err := json.Unmarshal(membersRaw, &members); err != nil {
		return nil, "", err
	}
	revSum := sha256.Sum256([]byte(gid + "|" + updated.UTC().Format(time.RFC3339Nano) + "|" + graphRaw + "|" + polRaw))
	revision := hex.EncodeToString(revSum[:16])

	doc := map[string]any{
		"id":                      gid,
		"name":                    name,
		"description":             desc,
		"type":                    typ,
		"project_id":              projID,
		"policy":                  policy,
		"members":                 members,
		"member_count":            len(members),
		"eligible_count":          eligibleCount,
		"healthy_count":           healthyCount,
		"healthy_runtime_members": healthyCount,
		"usage_count":             usageCount,
		"flow_usage_count":        usageCount,
		"balancer_usage_count":    balancers,
		"revision":                revision,
		"created_at":              created,
		"updated_at":              updated,
	}
	if directory {
		doc["flow_links"] = links
		doc["policy"] = map[string]any{"strategy": policy["strategy"], "minimum_healthy": policy["minimum_healthy"]}
		for _, member := range members {
			delete(member, "ip")
			delete(member, "domain")
		}
	} else {
		doc["graph"] = graph
	}
	return doc, projID, nil
}

func (a *APIPlane) handleListNodeGroups(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireAny(w, r, "connection_units.view", "connection_units.edit")
	if !ok {
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	directory := r.URL.Query().Get("view") == "directory"
	query := poolSelect
	if directory {
		query = poolDirectorySelect
	}
	rows, err := a.db.QueryContext(r.Context(), query+"WHERE g.project_id=$1 ORDER BY g.name,g.id", pid)
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	list := make([]map[string]any, 0)
	for rows.Next() {
		doc, _, err := scanPoolView(rows, directory)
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
	if directory {
		writeJSON(w, 200, map[string]any{"items": list, "count": len(list)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": list, "node_groups": list, "items": list, "count": len(list)})
}

func (a *APIPlane) handleGetNodeGroup(w http.ResponseWriter, r *http.Request, gid string) {
	op, ok := a.requireAny(w, r, "connection_units.view", "connection_units.edit")
	if !ok {
		return
	}
	doc, projID, err := a.loadNodeGroupDoc(r.Context(), gid)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "pool not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "pool lookup failed"})
		return
	}
	if !op.allowsResource(r, projID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, doc)
}

func (a *APIPlane) handleCreateNodeGroup(w http.ResponseWriter, r *http.Request) {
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
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Type        string         `json:"type"`
		Policy      map[string]any `json:"policy"`
		Graph       map[string]any `json:"graph"`
	}
	if err := decodeJSONLimit(r, &req, 512<<10); err != nil || !validPoolName(strings.TrimSpace(req.Name)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "pool name is required"})
		return
	}
	gid := randomHex(8)
	typ := strings.TrimSpace(req.Type)
	if typ == "" {
		typ = "logical"
	}
	pol := req.Policy
	if pol == nil {
		pol = map[string]any{
			"strategy":               "leastPing",
			"probe_url":              "http://www.gstatic.com/generate_204",
			"failure_mode":           "fail_closed",
			"minimum_healthy":        1,
			"probe_timeout_seconds":  3,
			"probe_interval_seconds": 60,
		}
	}
	graph := req.Graph
	if graph == nil {
		graph = map[string]any{
			"blocks": []any{
				map[string]any{"id": "gateway", "type": "gateway_root", "status": "ok", "position_x": 80, "position_y": 284, "data": map[string]any{"label": "Gateway · hop 0"}},
				map[string]any{"id": "continue", "type": "pool_output", "status": "ok", "position_x": 790, "position_y": 180, "data": map[string]any{"label": "Продолжить flow"}},
				map[string]any{"id": "internet", "type": "internet", "status": "ok", "position_x": 790, "position_y": 430, "data": map[string]any{"label": "Internet"}},
			},
			"edges":  []any{},
			"layout": map[string]any{},
		}
	}
	polBytes, _ := json.Marshal(pol)
	graphBytes, _ := json.Marshal(graph)

	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(r.Context(), `
		INSERT INTO node_groups (id, name, description, type, policy_json, graph_json, project_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb, $7, now(), now())`,
		gid, strings.TrimSpace(req.Name), req.Description, typ, string(polBytes), string(graphBytes), pid,
	); err != nil {
		poolWriteFailure(w, err)
		return
	}
	if err := syncPoolMembersFromGraph(r.Context(), tx, gid, graph); err != nil {
		if errors.Is(err, errBadPoolGraph) {
			badPoolGraph(w)
			return
		}
		storageFailure(w)
		return
	}
	if err := tx.Commit(); err != nil {
		storageFailure(w)
		return
	}
	doc, _, err := a.loadNodeGroupDoc(r.Context(), gid)
	if err != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusCreated, doc)
}

func poolWriteFailure(w http.ResponseWriter, err error) {
	var pg interface{ SQLState() string }
	if errors.As(err, &pg) && pg.SQLState() == "23505" {
		writeJSON(w, http.StatusConflict, map[string]string{
			"code":  "pool.name_taken",
			"error": "В этом проекте уже есть пул с таким названием. Укажите другое название.",
		})
		return
	}
	storageFailure(w)
}

func validPoolName(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= 120 && strings.IndexFunc(name, unicode.IsControl) < 0
}

// Wait for graph writers holding KEY SHARE before reading usage in a
// separate READ COMMITTED statement.
func lockPool(w http.ResponseWriter, r *http.Request, tx *sql.Tx, gid, project, revision string) (map[string]any, bool) {
	var id string
	if err := tx.QueryRowContext(r.Context(), `SELECT id FROM node_groups WHERE id=$1 AND project_id=$2 FOR UPDATE`, gid, project).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, 404, map[string]string{"error": "pool not found"})
		} else {
			storageFailure(w)
		}
		return nil, false
	}
	doc, _, err := scanPool(tx.QueryRowContext(r.Context(), poolSelect+"WHERE g.id=$1", gid))
	if err != nil {
		storageFailure(w)
		return nil, false
	}
	if revision != "" && revision != doc["revision"] {
		writeJSON(w, 409, map[string]string{"error": "pool changed", "code": "pool.changed"})
		return nil, false
	}
	return doc, true
}

func lockFlowPoint(ctx context.Context, tx *sql.Tx, project string, data map[string]any) error {
	gid := strField(data, "node_group_id")
	if gid == "" {
		return nil
	}
	var id string
	return tx.QueryRowContext(ctx, `SELECT id FROM node_groups WHERE id=$1 AND project_id=$2 FOR KEY SHARE`, gid, project).Scan(&id)
}

func (a *APIPlane) handleUpdateNodeGroup(w http.ResponseWriter, r *http.Request, gid string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.edit") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	_, projID, err := a.loadNodeGroupDoc(r.Context(), gid)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "pool not found"})
		return
	}
	if !op.allowsResource(r, projID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	var body map[string]any
	if err := decodeJSONLimit(r, &body, 2<<20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid pool payload"})
		return
	}
	if hasKey(body, "name") && !validPoolName(strField(body, "name")) {
		writeJSON(w, 400, map[string]string{"error": "invalid name", "code": "pool.name_invalid"})
		return
	}
	var polRaw, graphRaw string
	if pol, ok := body["policy"].(map[string]any); ok {
		b, _ := json.Marshal(pol)
		polRaw = string(b)
	}
	var graphMap map[string]any
	if g, ok := body["graph"].(map[string]any); hasKey(body, "graph") {
		if !ok {
			badPoolGraph(w)
			return
		}
		b, _ := json.Marshal(g)
		graphRaw = string(b)
		graphMap = g
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	if _, ok := lockPool(w, r, tx, gid, projID, strField(body, "revision")); !ok {
		return
	}

	_, err = tx.ExecContext(r.Context(), `
		UPDATE node_groups
		SET name = CASE WHEN $2 <> '' THEN $2 ELSE name END,
		    description = CASE WHEN $3 THEN $4 ELSE description END,
		    policy_json = CASE WHEN $5 <> '' THEN $5::jsonb ELSE policy_json END,
		    graph_json = CASE WHEN $6 <> '' THEN $6::jsonb ELSE graph_json END,
		    updated_at = greatest(clock_timestamp(),updated_at+interval '1 microsecond')
		WHERE id = $1`,
		gid, strField(body, "name"), hasKey(body, "description"), strField(body, "description"), polRaw, graphRaw,
	)
	if err != nil {
		poolWriteFailure(w, err)
		return
	}
	if graphMap != nil {
		if err := syncPoolMembersFromGraph(r.Context(), tx, gid, graphMap); err != nil {
			if errors.Is(err, errBadPoolGraph) {
				badPoolGraph(w)
				return
			}
			storageFailure(w)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		storageFailure(w)
		return
	}
	a.handleGetNodeGroup(w, r, gid)
}

func (a *APIPlane) handleUpdateNodeGroupGraph(w http.ResponseWriter, r *http.Request, gid string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.edit") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	_, projID, err := a.loadNodeGroupDoc(r.Context(), gid)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "pool not found"})
		return
	}
	if !op.allowsResource(r, projID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	var body map[string]any
	if err := decodeJSONLimit(r, &body, 2<<20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid graph body"})
		return
	}
	graphMap := body
	revision := strField(body, "revision")
	if nested, ok := body["graph"].(map[string]any); hasKey(body, "graph") {
		if !ok {
			badPoolGraph(w)
			return
		}
		graphMap = nested
	} else {
		delete(graphMap, "revision")
	}
	b, _ := json.Marshal(graphMap)
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()

	if _, ok := lockPool(w, r, tx, gid, projID, revision); !ok {
		return
	}
	if _, err := tx.ExecContext(r.Context(), `UPDATE node_groups SET graph_json = $2::jsonb, updated_at = greatest(clock_timestamp(),updated_at+interval '1 microsecond') WHERE id = $1`, gid, string(b)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save pool graph"})
		return
	}
	if err := syncPoolMembersFromGraph(r.Context(), tx, gid, graphMap); err != nil {
		if errors.Is(err, errBadPoolGraph) {
			badPoolGraph(w)
			return
		}
		storageFailure(w)
		return
	}
	if err := tx.Commit(); err != nil {
		storageFailure(w)
		return
	}
	a.handleGetNodeGroup(w, r, gid)
}

func (a *APIPlane) handleDeleteNodeGroup(w http.ResponseWriter, r *http.Request, gid string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.delete") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	_, projID, err := a.loadNodeGroupDoc(r.Context(), gid)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "pool not found"})
		return
	}
	if !op.allowsResource(r, projID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	var held bool
	if err = tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,84))`, projID).Scan(&held); err != nil {
		storageFailure(w)
		return
	}
	if !held {
		writeJSON(w, 409, map[string]string{"error": "project busy", "code": "pool.busy"})
		return
	}
	revision := strings.TrimSpace(r.URL.Query().Get("revision"))
	if revision == "" {
		writeJSON(w, 409, map[string]string{"error": "pool revision required", "code": "pool.changed"})
		return
	}
	doc, ok := lockPool(w, r, tx, gid, projID, revision)
	if !ok {
		return
	}
	if doc["balancer_usage_count"] != 0 || doc["flow_usage_count"] != 0 {
		writeJSON(w, 409, map[string]string{"error": "pool in use", "code": "pool.in_use"})
		return
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM node_groups WHERE id=$1 AND project_id=$2`, gid, projID); err != nil {
		writeJSON(w, 409, map[string]string{"error": "pool in use", "code": "pool.in_use"})
		return
	}
	if err = tx.Commit(); err != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": gid})
}

var errBadPoolGraph = errors.New("invalid pool blocks or node assignments")

func badPoolGraph(w http.ResponseWriter) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": errBadPoolGraph.Error()})
}

// Validate the entire membership projection before treating an empty set as
// an instruction to remove all members.
func poolAssignments(graph map[string]any) ([]map[string]any, error) {
	blocks, ok := graph["blocks"].([]any)
	if !ok {
		return nil, errBadPoolGraph
	}
	var assignments []map[string]any
	for _, raw := range blocks {
		block, ok := raw.(map[string]any)
		if !ok || strField(block, "type") == "" {
			return nil, errBadPoolGraph
		}
		data, _ := block["data"].(map[string]any)
		kind := strField(block, "type")
		if !flowconfig.SupportsBlock(kind, true) {
			return nil, errBadPoolGraph
		}
		if kind != "transit_node" {
			if _, present := data["assigned_node_ids"]; present {
				return nil, errBadPoolGraph
			}
			continue
		}
		list, ok := data["assigned_node_ids"].([]any)
		if !ok {
			return nil, errBadPoolGraph
		}
		for _, id := range list {
			if val, ok := id.(string); !ok || !agentIDPattern.MatchString(val) {
				return nil, errBadPoolGraph
			}
		}
		assignments = append(assignments, data)
	}
	return assignments, nil
}

func syncPoolMembersFromGraph(ctx context.Context, tx *sql.Tx, gid string, graph map[string]any) error {
	groups, err := poolAssignments(graph)
	if err != nil {
		return err
	}
	wanted := map[string]bool{}
	for _, data := range groups {
		for _, id := range data["assigned_node_ids"].([]any) {
			wanted[id.(string)] = true
		}
	}
	ids := make([]string, 0, len(wanted))
	for id := range wanted {
		ids = append(ids, id)
	}
	if len(ids) > 0 {
		var invalid bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT 1 FROM nodes n JOIN node_groups g ON g.id=$1 WHERE n.id=ANY($2::text[])
 AND (n.project_id IS DISTINCT FROM g.project_id OR n.status='removed' OR n.node_type='subscription'))`, gid, ids).Scan(&invalid)
		if err != nil {
			return err
		}
		if invalid {
			return errBadPoolGraph
		}
	}
	// Serialize membership writes with the parent group update. Preserve overrides on retained nodes.
	if _, err := tx.ExecContext(ctx, `INSERT INTO node_group_members(node_id,group_id,enabled,drained,priority,weight,created_at)
 SELECT nid,$1,true,false,0,100,now() FROM unnest($2::text[]) nid ORDER BY nid
 ON CONFLICT(node_id,group_id) DO NOTHING`, gid, ids); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM node_group_members WHERE group_id=$1 AND NOT(node_id=ANY($2::text[]))`, gid, ids)
	return err
}

func changePoolGraphMember(graph map[string]any, nodeID string, add bool) error {
	if len(graph) == 0 {
		graph["blocks"] = []any{}
	}
	groups, err := poolAssignments(graph)
	if err != nil {
		return err
	}
	for _, data := range groups {
		ids := data["assigned_node_ids"].([]any)
		if add {
			for _, id := range ids {
				if id == nodeID {
					return nil
				}
			}
		} else {
			keep := ids[:0]
			for _, id := range ids {
				if id != nodeID {
					keep = append(keep, id)
				}
			}
			data["assigned_node_ids"] = keep
		}
	}
	if !add {
		return nil
	}
	switch len(groups) {
	case 0:
		graph["blocks"] = append(graph["blocks"].([]any), map[string]any{
			"id": "transit_" + randomHex(8), "type": "transit_node", "position_x": 400, "position_y": 284,
			"data": map[string]any{"assigned_node_ids": []any{nodeID}},
		})
	case 1:
		groups[0]["assigned_node_ids"] = append(groups[0]["assigned_node_ids"].([]any), nodeID)
	default:
		return errors.New("select a transit block using the pool graph")
	}
	return nil
}

func (a *APIPlane) mutatePoolMember(w http.ResponseWriter, r *http.Request, op *Operator, gid, nodeID, action string, attrs ...any) {
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	var project, raw string
	err = tx.QueryRowContext(ctx, `SELECT project_id, coalesce(graph_json::text,'{}') FROM node_groups WHERE id=$1 FOR UPDATE`, gid).Scan(&project, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "pool not found"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	if !op.allowsResource(r, project) {
		writeJSON(w, 403, map[string]string{"error": "project access denied"})
		return
	}
	if action == "add" {
		var valid bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM nodes WHERE id=$1 AND project_id=$2 AND status<>'removed' AND node_type NOT IN ('bot_runner','subscription'))`, nodeID, project).Scan(&valid); err != nil {
			storageFailure(w)
			return
		}
		if !valid {
			writeJSON(w, 404, map[string]string{"error": "node not found"})
			return
		}
	}
	if action != "update" {
		var graph map[string]any
		if json.Unmarshal([]byte(raw), &graph) != nil || graph == nil {
			storageFailure(w)
			return
		}
		if err := changePoolGraphMember(graph, nodeID, action == "add"); err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		b, err := json.Marshal(graph)
		if err != nil {
			storageFailure(w)
			return
		}
		raw = string(b)
	}
	var query string
	switch action {
	case "add":
		query = `INSERT INTO node_group_members(group_id,node_id,enabled,drained,priority,weight,created_at)
        VALUES($1,$2,$3,$4,$5,$6,now()) ON CONFLICT(node_id,group_id) DO UPDATE SET enabled=excluded.enabled,drained=excluded.drained,priority=excluded.priority,weight=excluded.weight`
	case "update":
		query = `UPDATE node_group_members SET enabled=coalesce($3,enabled),drained=coalesce($4,drained),priority=coalesce($5,priority),weight=coalesce($6,weight)
 WHERE group_id=$1 AND node_id=$2 AND NOT EXISTS (SELECT FROM nodes WHERE id=$2 AND node_type='subscription')`
	case "delete":
		query = `DELETE FROM node_group_members WHERE group_id=$1 AND node_id=$2`
	default:
		storageFailure(w)
		return
	}
	result, err := tx.ExecContext(ctx, query, append([]any{gid, nodeID}, attrs...)...)
	if !changedRow(w, result, err) {
		return
	}
	if _, err = tx.ExecContext(ctx, `UPDATE node_groups SET graph_json=$2::jsonb, updated_at=clock_timestamp() WHERE id=$1`, gid, raw); err != nil || tx.Commit() != nil {
		storageFailure(w)
		return
	}
	a.handleGetNodeGroup(w, r, gid)
}
