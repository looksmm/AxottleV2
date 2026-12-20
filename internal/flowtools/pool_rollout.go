package flowtools

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/auth"
)

// Keep the compiled snapshot and the cache check on exactly the same inputs.
func loadCompilePool(ctx context.Context, db *sql.DB, project, id string) (dcPool, error) {
	var p dcPool
	var policy, graph, members []byte
	err := db.QueryRowContext(ctx, `SELECT g.id,g.name,g.updated_at,coalesce(g.policy_json,'{}'),coalesce(g.graph_json,'{}'),
 coalesce((SELECT jsonb_agg(jsonb_build_object('NodeID',m.node_id,'Enabled',m.enabled,'Drained',m.drained,'Priority',m.priority,'Weight',m.weight)) FROM node_group_members m WHERE m.group_id=g.id),'[]')
 FROM node_groups g WHERE g.id=$1 AND (g.project_id=$2 OR g.project_id IS NULL)`, id, project).Scan(&p.ID, &p.Name, &p.UpdatedAt, &policy, &graph, &members)
	if err != nil {
		return p, err
	}
	var g struct {
		Blocks []dcBlock
		Edges  []dcEdge
	}
	var list []dcPoolMember
	if err = json.Unmarshal(graph, &g); err != nil {
		return p, err
	}
	if err = json.Unmarshal(policy, &p.Policy); err != nil {
		return p, err
	}
	if err = json.Unmarshal(members, &list); err != nil {
		return p, err
	}
	p.Blocks, p.Edges = g.Blocks, g.Edges
	p.Members = make(map[string]dcPoolMember, len(list))
	for _, m := range list {
		p.Members[m.NodeID] = m
	}
	return p, nil
}

func poolDigest(p dcPool) string {
	// Ignore renames and canvas coordinates, but retain rule order.
	p.Name, p.UpdatedAt = "", time.Time{}
	p.Blocks = slices.Clone(p.Blocks)
	for i := range p.Blocks {
		p.Blocks[i].PositionX, p.Blocks[i].PositionY = 0, 0
	}
	raw, _ := json.Marshal(p)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func poolDigests(pools map[string]dcPool) map[string]string {
	out := make(map[string]string, len(pools))
	for id, p := range pools {
		out[id] = poolDigest(p)
	}
	return out
}

type poolUpdate struct {
	Pool   string `json:"pool_id"`
	Digest string `json:"digest"`
	Active string `json:"active_version_id"`
}

type poolFlowRow struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	State  string      `json:"state"`
	Update *poolUpdate `json:"update,omitempty"`
}

type poolSource struct {
	id, name, active string
	pending          bool
	applied          []byte
	compiled         time.Time
}

// Look up BOTH versions. Removing a reference from a draft is not consent
// to remove it from the published subscription. Never include historical versions.
func poolSources(ctx context.Context, db *sql.DB, project, pool, flow string) ([]poolSource, error) {
	rows, err := db.QueryContext(ctx, `SELECT b.id,b.name,coalesce(b.active_version_id,''),
 EXISTS(SELECT FROM core_flow_apply_operations o WHERE o.project_id=b.project_id AND o.flow_id=b.id AND o.status IN ('reconciliation_required','removing')),
 coalesce(p.summary_json,'{}'),coalesce(p.created_at,'epoch')
 FROM connection_bundles b
 LEFT JOIN connection_bundle_versions v ON v.id=b.active_version_id AND v.bundle_id=b.id
 LEFT JOIN flow_compile_plans p ON p.id=v.compile_plan_id AND p.bundle_id=b.id
 WHERE b.project_id=$1 AND ($3='' OR b.id=$3) AND b.status<>'archived' AND EXISTS (
 SELECT FROM connection_bundle_versions ref CROSS JOIN LATERAL
 jsonb_array_elements(CASE WHEN jsonb_typeof(ref.graph_snapshot_json->'blocks')='array'
 THEN ref.graph_snapshot_json->'blocks' ELSE '[]' END) x
 WHERE ref.bundle_id=b.id AND ref.id IN (b.active_version_id,b.draft_version_id)
 AND btrim(x#>>'{data,node_group_id}')=$2)
 ORDER BY b.name,b.id`, project, pool, flow)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []poolSource
	for rows.Next() {
		var s poolSource
		if err := rows.Scan(&s.id, &s.name, &s.active, &s.pending, &s.applied, &s.compiled); err != nil {
			return nil, err
		}
		items = append(items, s)
	}
	return items, rows.Err()
}

func poolCandidate(src poolSource, pool string, in dcCompileInput) poolFlowRow {
	row := poolFlowRow{ID: src.id, Name: src.name, State: "review"}
	if src.pending {
		row.State = "pending"
		return row
	}
	if src.active == "" {
		row.State = "unpublished"
		return row
	}
	var old map[string]any
	if json.Unmarshal(src.applied, &old) != nil || old["compiler"] != "direct-go" {
		return row
	}
	fresh, ok, err := buildDirectCompilePlan(in)
	if err != nil || !ok {
		return row
	}
	// Compare the actual compiler input, including routing, entry settings and
	// squad. The editor may save into the same draft ID many times.
	raw, err := json.Marshal(fresh)
	var now map[string]any
	if err != nil || json.Unmarshal(raw, &now) != nil {
		return row
	}
	for _, k := range []string{"bundle_id", "project_id", "version_id", "mode", "bundle_snapshot", "configurator", "graph_snapshot", "geo_direct"} {
		if !reflect.DeepEqual(old[k], now[k]) {
			row.State = "draft"
			return row
		}
	}
	primary, ok := in.Pools[pool]
	if !ok {
		row.State = "draft"
		return row
	}
	versions, _ := old["pool_versions"].(map[string]any)
	changed := false
	for id, p := range in.Pools {
		differs := versions[id] != poolDigest(p)
		if versions == nil {
			differs = p.UpdatedAt.After(src.compiled)
		}
		if !differs {
			continue
		}
		if id != pool {
			row.State = "other_pool"
			return row
		}
		changed = true
	}
	if !changed {
		row.State = "current"
		return row
	}
	if fresh["status"] != "compiled" {
		row.State = "invalid"
		return row
	}
	row.State = "ready"
	row.Update = &poolUpdate{Pool: pool, Digest: poolDigest(primary), Active: src.active}
	return row
}

func loadPoolRow(ctx context.Context, db *sql.DB, project, pool string, src poolSource) poolFlowRow {
	if src.active != "" && !src.pending {
		in, ok, err := loadDirectCompileInput(ctx, db, project, src.id)
		if err == nil && ok {
			return poolCandidate(src, pool, in)
		}
		return poolFlowRow{ID: src.id, Name: src.name, State: "review"}
	}
	return poolCandidate(src, pool, dcCompileInput{})
}

func validPoolUpdate(ctx context.Context, db *sql.DB, project, flow string, want poolUpdate) bool {
	if !identifier.MatchString(want.Pool) || want.Active == "" || len(want.Digest) != 64 {
		return false
	}
	rows, err := poolSources(ctx, db, project, want.Pool, flow)
	if err != nil || len(rows) != 1 {
		return false
	}
	row := loadPoolRow(ctx, db, project, want.Pool, rows[0])
	return row.Update != nil && *row.Update == want
}

// Read-only review. Explicit operator actions use the existing, permission-
// checked /compile and /apply endpoints serially, never an implicit save hook.
func (s *LocalReality) PoolRollout(w http.ResponseWriter, r *http.Request, read Reader) bool {
	id, ok := strings.CutPrefix(r.URL.Path, "/api/v1/node-groups/")
	if !ok || r.Method != http.MethodGet {
		return false
	}
	id, ok = strings.CutSuffix(id, "/rollout")
	if !ok || !identifier.MatchString(id) {
		return false
	}
	project := r.Header.Get("X-Axottle-Project")
	var actor struct {
		Admin       bool     `json:"is_admin"`
		Super       bool     `json:"is_bootstrap_superuser"`
		Permissions []string `json:"permissions"`
	}
	if code := read(r, "/api/v1/auth/me", &actor); code != 200 {
		w.WriteHeader(code)
		return true
	}
	a := auth.Admin{Permissions: actor.Permissions}
	admin := actor.Admin || actor.Super
	if !admin && !a.Can(auth.PermUnitsView) {
		w.WriteHeader(403)
		return true
	}
	var group struct {
		ID      string
		Project string `json:"project_id"`
	}
	if !identifier.MatchString(project) || read(r, "/api/v1/node-groups/"+id, &group) != 200 || group.ID != id || group.Project != project {
		w.WriteHeader(404)
		return true
	}
	sources, err := poolSources(r.Context(), s.Database, project, id, "")
	if err != nil {
		w.WriteHeader(503)
		return true
	}
	rows := make([]poolFlowRow, 0, len(sources))
	for _, src := range sources {
		if flowAccess(r, read, src.id, project) != 200 {
			continue
		}
		rows = append(rows, loadPoolRow(r.Context(), s.Database, project, id, src))
	}
	w.Header().Set("Cache-Control", "private, no-store")
	response(w, 200, map[string]any{"pool_id": id, "flows": rows, "can_apply": admin || a.Can(auth.PermUnitsApply)})
	return true
}
