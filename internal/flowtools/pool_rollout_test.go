package flowtools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func TestPoolPublicationGuards(t *testing.T) {
	in := balancedPoolInput()
	in.Configurator.Mode = ConfiguratorModeInjectHosts
	old, ok, err := buildDirectCompilePlan(in)
	if !ok || err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(old)
	src := poolSource{active: "active", id: in.Bundle.ID, applied: b, compiled: time.Now()}
	check := func(s string) {
		t.Helper()
		row := poolCandidate(src, "grp-ai", in)
		if row.State != s || (row.Update != nil) != (s == "ready") {
			t.Fatalf("expected %s, got %+v", s, row)
		}
	}
	check("current")
	pool := in.Pools["grp-ai"]
	pool.Name = "A display name"
	pool.Blocks[0].PositionX += 12
	in.Pools[pool.ID] = pool
	check("current")
	pool.Blocks[1].Data["psiphon_port"] = 1081
	check("ready")
	in.Bundle.InternalSquadID = "changed"
	check("draft")
	in.Bundle.InternalSquadID = "squad_1"
	in.Configurator.Fingerprint = "chrome"
	check("draft")
	in.Configurator.Fingerprint = ""
	in.Edges[0].Priority++
	check("draft")
	in.Edges[0].Priority--
	in.Pools["grp-eu"].Policy["strategy"] = "random"
	check("other_pool")
	src.pending = true
	check("pending")
	src.pending = false
	src.active = ""
	check("unpublished")
	// Legacy plans have no digests. Only pool edits after compilation count.
	src.active = "active"
	delete(old, "pool_versions")
	src.applied, _ = json.Marshal(old)
	pool.UpdatedAt = src.compiled.Add(time.Minute)
	in.Pools[pool.ID] = pool
	check("ready")
}

func TestPoolRolloutAccessAndMembership(t *testing.T) {
	db := engineFixture(t, "connection_bundles connection_bundle_versions flow_graphs flow_blocks flow_edges flow_compile_plans flow_balancers node_groups node_group_members nodes node_ips agents node_config_contributions core_flow_apply_operations system_settings health_unit_status connection_bundle_nodes")
	api := nativeengine.NewAPIPlane(db, nil)
	service := LocalReality{Database: db}
	fixtureSQL(t, db, `INSERT INTO node_groups(id,project_id,type,name) VALUES ('pool','project','transit_pool','Pool');
 INSERT INTO nodes(id,project_id,name,ip) VALUES ('node','project','Node','192.0.2.1');
 INSERT INTO node_group_members(group_id,node_id,enabled,weight,priority) VALUES('pool','node',true,1,1);
 INSERT INTO connection_bundles(id,name,project_id,draft_version_id) VALUES('flow','Fixture','project','draft'),('other','Other','other','unrelated');
 INSERT INTO connection_bundle_versions(id,bundle_id,version_number,version_type,graph_snapshot_json)
 SELECT draft_version_id,id,1,'draft','{"blocks":[{"data":{"node_group_id":"pool"}}]}' FROM connection_bundles;`)
	ctx := t.Context()
	a, err := loadCompilePool(ctx, db, "project", "pool")
	if err != nil || !a.Members["node"].Enabled {
		t.Fatal(err)
	}
	if _, err := loadCompilePool(ctx, db, "other", "pool"); err == nil {
		t.Fatal("cross-project pool")
	}
	fixtureSQL(t, db, `UPDATE node_group_members SET drained=true WHERE group_id='pool'`)
	b, err := loadCompilePool(ctx, db, "project", "pool")
	if err != nil || poolDigest(a) == poolDigest(b) {
		t.Fatal("member edit lost", err)
	}
	src, err := poolSources(ctx, db, "project", "pool", "")
	if err != nil || len(src) != 1 || src[0].id != "flow" {
		t.Fatalf("pool references: %v %v", src, err)
	}
	if validPoolUpdate(ctx, db, "project", "flow", poolUpdate{Pool: "pool", Active: "gone", Digest: poolDigest(a)}) {
		t.Fatal("stale authorization")
	}
	get := func(want int) {
		t.Helper()
		req := fixtureRequest("GET", "node-groups/pool/rollout", "")
		w := httptest.NewRecorder()
		if !service.PoolRollout(w, req, func(r *http.Request, path string, out any) int { code, _ := api.TryReadJSON(r, path, out); return code }) || w.Code != want {
			t.Fatalf("%d: %s", w.Code, w.Body.String())
		}
		if want == 200 {
			var doc struct {
				Flows []poolFlowRow
				Apply bool `json:"can_apply"`
			}
			if json.Unmarshal(w.Body.Bytes(), &doc) != nil || len(doc.Flows) != 1 || doc.Flows[0].State != "unpublished" || !doc.Apply {
				t.Fatal(w.Body.String())
			}
		}
	}
	get(200)
	fixtureSQL(t, db, `UPDATE admins SET permissions='[]'`)
	get(403)
}

func TestSharedExitAddingWarpToLiveDirectAndHealingCollision(t *testing.T) {
	in := balancedPoolInput()
	in.Configurator.Mode = ConfiguratorModeInjectHosts
	in.Pools["grp-ai"].Blocks[0].Data["reality"].(map[string]any)["shortIds"] = []any{}
	doc, _, _ := buildDirectCompilePlan(in)
	raw, _ := json.Marshal(doc)
	var parsed compiledPlanDoc
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	tr := &parsed.Profiles[1]
	node := "node-ne1"
	spec := extractEntryClientTransport(&parsed.Profiles[0])
	makeExit := func(previous map[string]any, active []activeTransitInbound) (map[string]any, []activeTransitInbound) {
		t.Helper()
		cfg, list, _, _, err := buildPerExitNodeConfig(node, in.Nodes[node], tr, previous, active, testServiceID, true, spec)
		if err != nil {
			t.Fatal(err)
		}
		return cfg, list
	}
	var ai string
	for tag, block := range tr.InboundBlockIDs {
		if strings.HasPrefix(block, "pool-ai/") {
			ai = tag
		}
	}
	if ai == "" {
		t.Fatal("missing AI listener")
	}
	ids := tr.InboundNodeIDs[ai]
	delete(tr.InboundNodeIDs, ai)
	direct, live := makeExit(nil, nil)
	tr.InboundNodeIDs[ai] = ids
	merged, active := makeExit(direct, live)
	var ordinary, warp activeTransitInbound
	for _, inb := range active {
		if inb.ClientTransport {
			continue
		}
		if inb.IsWarp {
			warp = inb
		} else {
			ordinary = inb
		}
	}
	if warp.PrivateKey == "" || ordinary.PrivateKey != live[0].PrivateKey || ordinary.PrivateKey == warp.PrivateKey || ordinary.ShortID == warp.ShortID {
		t.Fatal("wrong role reused")
	}
	for _, item := range sliceAny(merged["inbounds"]) {
		obj := item.(map[string]any)
		if obj["tag"] != warp.Tag {
			continue
		}
		rs := obj["streamSettings"].(map[string]any)["realitySettings"].(map[string]any)
		rs["privateKey"] = ordinary.PrivateKey
		rs["shortIds"] = []any{ordinary.ShortID}
	}
	repaired, newLive := makeExit(merged, active)
	_, again := makeExit(repaired, newLive)
	keys := map[string]string{}
	for _, v := range newLive {
		if v.IsWarp && !v.ClientTransport && (v.PrivateKey == ordinary.PrivateKey || v.ShortID == ordinary.ShortID) {
			t.Fatal("old collision retained")
		}
		if v.Tag == ordinary.Tag && v.PrivateKey != ordinary.PrivateKey {
			t.Fatal("direct credentials rotated")
		}
		keys[v.Tag] = v.PrivateKey
	}
	if len(keys) != 4 || len(again) != 4 {
		t.Fatal("expected distinct client and transit roles")
	}
	for _, v := range again {
		if keys[v.Tag] != v.PrivateKey {
			t.Fatal("reapply rotated a healthy listener")
		}
	}
}
