package flowtools

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func TestDetachedProxyDraft(t *testing.T) {
	db := swedenDB(t)
	fixtureSQL(t, db, `INSERT INTO connection_bundles(id,name,project_id,draft_version_id) VALUES('flow','Fixture','project','draft');
 INSERT INTO connection_bundle_versions(id,bundle_id,version_number,version_type,graph_snapshot_json) VALUES('draft','flow',1,'draft','{}');
 INSERT INTO flow_graphs(id,bundle_id,version_id) VALUES('graph','flow','draft')`)
	api := nativeengine.NewAPIPlane(db, nil)
	const path = "connection-units/flow/graph"
	read := httptest.NewRecorder()
	if !api.Handle(read, fixtureRequest("GET", path, "")) || read.Code != 200 {
		t.Fatal("load graph", read.Code)
	}
	in := swedenFixture()
	in.Blocks[1].Data["advanced"] = map[string]any{"port": 9443}
	in.Blocks = append(in.Blocks, dcBlock{ID: "spare", Type: "external_proxy", Data: map[string]any{"proxy_park_item_id": "dormant"}})
	payload, err := json.Marshal(map[string]any{"blocks": in.Blocks, "edges": in.Edges})
	if err != nil {
		t.Fatal(err)
	}
	save := fixtureRequest("PUT", path, string(payload))
	save.Header.Set("X-Axottle-Graph-Stamp", read.Header().Get("X-Axottle-Graph-Stamp"))
	saved := httptest.NewRecorder()
	if !api.Handle(saved, save) || saved.Code != 200 {
		t.Fatal("save graph", saved.Code, saved.Body)
	}
	// This fixture intentionally has no proxy_park_items table. A disconnected
	// proxy must survive the database round trip without any lookup.
	loaded, ok, err := loadDirectCompileInput(t.Context(), db, "project", "flow")
	if err != nil || !ok || !slices.ContainsFunc(loaded.Blocks, func(b dcBlock) bool { return b.ID == "spare" && b.Data["proxy_park_item_id"] == "dormant" }) {
		t.Fatal("draft lost the proxy or looked up its credentials", err)
	}
	plan := readPalette(t, loaded, "compiled")
	if len(plan.Palette.ProxyAuth) > 0 || len(plan.Palette.Resources) > 0 || len(plan.Profiles) != 1 {
		t.Fatal("draft-only proxy entered the plan")
	}
}

func TestDetachedProxyCDNPool(t *testing.T) {
	in := yandexFixture()
	in.Blocks[1].Data["cdn_family"] = "ipv4"
	in.Blocks = slices.Delete(in.Blocks, 2, 3)
	in.Edges = []dcEdge{in.Edges[0], in.Edges[1], in.Edges[4]}
	delete(in.Pools, "grp-ai")
	want := readPalette(t, in, "compiled")
	proxy := dcBlock{ID: "saved-proxy", Type: "external_proxy", Data: map[string]any{"proxy_park_item_id": "parked"}}
	in.Blocks = append(in.Blocks, proxy)
	in.Park.Proxies = map[string]flowconfig.Proxy{"parked": {ID: "parked", Address: "edge.example.org", Port: 1080, Type: "socks", Secret: "ref"}}
	if keys := graphResources(in); len(keys) != 0 {
		t.Fatal("looked up an unused proxy", keys)
	}
	doc, ok, err := buildDirectCompilePlan(in)
	if !ok || err != nil || doc["status"] != "compiled" {
		t.Fatalf("compile with a detached proxy: %v %v %v", ok, err, doc["issues"])
	}
	issues := doc["issues"].([]map[string]any)
	if !slices.ContainsFunc(issues, func(i map[string]any) bool {
		return i["code"] == "flow.unused_proxy" && i["severity"] == "info" && i["block_id"] == proxy.ID
	}) {
		t.Fatal("expected a navigable note for the idle proxy", issues)
	}
	snapshot := doc["graph_snapshot"].(map[string]any)
	if !reflect.DeepEqual(snapshot["blocks"], in.Blocks) || !reflect.DeepEqual(snapshot["edges"], in.Edges) || len(in.Blocks) != 5 {
		t.Fatal("the full diagram must survive a round trip")
	}
	got := readPalette(t, in, "compiled")
	if got.Revision != want.Revision || !reflect.DeepEqual(got.Profiles, want.Profiles) || !reflect.DeepEqual(got.Palette, want.Palette) || len(got.Palette.ProxyAuth) != 0 {
		t.Fatal("a disconnected proxy changed the reviewed route")
	}
}

func TestDetachedProxyGuard(t *testing.T) {
	proxy := dcBlock{ID: "proxy", Type: "external_proxy", Data: map[string]any{"proxy_park_item_id": "p"}}
	for _, mode := range []string{"only exit", "outgoing only", "conditional only", "other entry missing route", "blackhole", "nested", "connected invalid"} {
		t.Run(mode, func(t *testing.T) {
			in := simplePalette()
			in.Park.Proxies = map[string]flowconfig.Proxy{"p": {ID: "p", Address: "edge.example.org", Port: 1080, Type: "socks"}}
			in.Blocks = append(in.Blocks, proxy)
			switch mode {
			case "only exit":
				in.Edges = in.Edges[:1]
			case "outgoing only":
				in.Edges = append(in.Edges, dcEdge{ID: "orphan", SourceBlockID: proxy.ID, TargetBlockID: "end"})
			case "conditional only":
				in.Edges[1].Condition = map[string]any{"route_mode": "conditions", "conditions": []any{map[string]any{"type": "domain", "values": []any{"example.org"}}}}
			case "other entry missing route":
				in.Blocks = append(in.Blocks, dcBlock{ID: "entry-2", Type: "entry_node", Data: map[string]any{"assigned_node_ids": []any{"node-ne1"}}})
			case "blackhole":
				in.Blocks[3].Type = "blackhole"
			case "nested":
				in = yandexFixture()
				pool := in.Pools["grp-eu"]
				pool.Blocks = append(pool.Blocks, proxy)
				in.Pools["grp-eu"] = pool
			case "connected invalid":
				in.Edges[1].TargetBlockID = proxy.ID
				in.Park.Proxies = nil
			}
			readPalette(t, in, "failed")
		})
	}
}

func TestDetachedProxyReconnected(t *testing.T) {
	in := simplePalette()
	want := readPalette(t, in, "compiled")
	proxy := dcBlock{ID: "proxy", Type: "external_proxy", Data: map[string]any{"proxy_park_item_id": "p"}}
	in.Blocks = append(in.Blocks, proxy)
	parked := readPalette(t, in, "compiled")
	if parked.Palette.ViaEntry != want.Palette.ViaEntry || parked.Revision != want.Revision {
		t.Fatal("detached proxy changed delivery")
	}
	// A second block may reference the same proxy from a live route.
	in.Park.Proxies = map[string]flowconfig.Proxy{"p": {ID: "p", Type: "http", Address: "edge.example.org", Port: 8080, Secret: "test-reference"}}
	proxy.ID = "copy"
	in.Blocks = append(in.Blocks, proxy)
	in.Edges[1].TargetBlockID = "copy"
	if _, ok := graphResources(in)["proxy:p"]; !ok {
		t.Fatal("missing connected shared resource")
	}
	p := readPalette(t, in, "compiled")
	if p.Revision == parked.Revision || !p.Palette.ViaEntry || len(p.Palette.ProxyAuth) != 1 {
		t.Fatal("connected proxy not restored")
	}
	outs := sliceAny(p.Profiles[0].Body["outbounds"])
	if len(outs) != 2 || cloneMap(outs[1])["protocol"] != "http" {
		t.Fatal("expected exactly one proxy")
	}
}
