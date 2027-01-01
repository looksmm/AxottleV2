package flowtools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2-sdk/contracttest"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func simplePalette() dcCompileInput {
	in := balancedPoolInput()
	in.Blocks = []dcBlock{in.Blocks[0], in.Blocks[1], {ID: "end", Type: "internet"}}
	in.Pools = nil
	in.Edges = []dcEdge{{ID: "start", SourceBlockID: "gw-1", TargetBlockID: "entry-1"}, {ID: "default", SourceBlockID: "entry-1", TargetBlockID: "end"}}
	in.Configurator.Mode = ConfiguratorModeInjectHosts
	return in
}
func readPalette(t *testing.T, in dcCompileInput, want string) compiledPlanDoc {
	t.Helper()
	d, ok, e := buildDirectCompilePlan(in)
	if !ok || e != nil || d["status"] != want {
		t.Fatalf("compile %v %v, status %v, issues %v", ok, e, d["status"], d["issues"])
	}
	raw, _ := json.Marshal(d)
	var p compiledPlanDoc
	if json.Unmarshal(raw, &p) != nil {
		t.Fatal("invalid plan")
	}
	return p
}
func TestSelectedFlowTools(t *testing.T) {
	if flowconfig.SupportsBlock("openflux", false) || flowconfig.SupportsBlock("l4_relay", true) {
		t.Fatal("wrong scope")
	}
	for _, kind := range []string{"external_ingress", "l4_relay", "external_transit_node", "external_proxy", "blackhole"} {
		if !flowconfig.SupportsBlock(kind, false) {
			t.Fatal(kind)
		}
	}
	in := simplePalette()
	in.Blocks = append(in.Blocks,
		dcBlock{ID: "proxy", Type: "external_proxy", Data: map[string]any{"proxy_type": "socks", "address": "proxy.example.org", "port": 1080}},
		dcBlock{ID: "third", Type: "external_transit_node", Data: map[string]any{"vless_uri": "vless://ae04b420-a48b-4be0-97b5-bc8b537dbd25@edge.example.org:443?security=tls&type=ws&path=%2Fecho&sni=test.example.org"}},
		dcBlock{ID: "drop", Type: "blackhole", Data: map[string]any{"response_type": "http"}})
	for _, id := range []string{"proxy", "third", "drop"} {
		in.Edges = append(in.Edges, dcEdge{ID: id, SourceBlockID: "entry-1", TargetBlockID: id, Condition: map[string]any{"route_mode": "conditions", "conditions": []any{map[string]any{"type": "domain", "values": []any{id + ".example.org"}}}}})
	}
	p := readPalette(t, in, "compiled")
	entry := p.Profiles[0]
	outs := sliceAny(entry.Body["outbounds"])
	if !p.Palette.ViaEntry || len(outs) != 4 || len(buildExitRouteMap("test", outs)) != 0 {
		t.Fatal("external outputs must not bypass the routing policy")
	}
	o, rules, _, _, err := rebindTransitOutbounds(&entry, nil, nil, in.Nodes, &transitAccess{})
	if err != nil || len(rules) != 4 || len(o) != 4 {
		t.Fatalf("routes on apply %d %d %v", len(rules), len(o), err)
	}
	for i, proto := range []string{"freedom", "socks", "vless", "blackhole"} {
		if o[i].(map[string]any)["protocol"] != proto {
			t.Fatal(proto)
		}
	}
	if rules[3].(map[string]any)["outboundTag"] != "DIRECT" {
		t.Fatal("catch-all shadowed rule")
	}
	in.Blocks[4].Data["vless_uri"] = "vless://bad"
	readPalette(t, in, "failed")
	in.Blocks[4].Data["vless_uri"] = "vless://ae04b420-a48b-4be0-97b5-bc8b537dbd25@127.0.0.1:8443"
	readPalette(t, in, "failed")
}
func TestPaletteIngress(t *testing.T) {
	in := simplePalette()
	in.Blocks = append(in.Blocks, dcBlock{ID: "outside", Type: "external_ingress", Data: map[string]any{"address": "front.example.org", "port": 8443}})
	in.Blocks[1].Type = "transit_node"
	in.Edges[0].TargetBlockID = "outside"
	in.Edges = append(in.Edges, dcEdge{SourceBlockID: "outside", TargetBlockID: "entry-1"})
	p := readPalette(t, in, "compiled")
	if in.Blocks[1].Type != "transit_node" || p.Palette.Fronts["node-ru5"][0].Port != 8443 || p.Palette.Fronts["node-ru5"][0].TargetPort != 443 {
		t.Fatal("front or draft changed")
	}
	in.Edges[0].Condition = map[string]any{"route_mode": "select"}
	readPalette(t, in, "failed")
	in.Edges[0].Condition = nil
	in.Blocks[3].Type = "l4_relay"
	in.Blocks[3].Data = map[string]any{"haproxy_resource_id": "ha", "haproxy_listener_id": "port"}
	readPalette(t, in, "failed")
	in.Park.HA = map[string]flowconfig.HAResource{"ha": {ID: "ha", Kind: "instance", Spec: json.RawMessage(`{"instance":{"node_id":"node-ne1","address":"ha.example.org","listeners":[{"id":"port","port":8443}]}}`)}}
	p = readPalette(t, in, "compiled")
	in.Edges[len(in.Edges)-1].EdgeType = "fallback"
	readPalette(t, in, "failed")
	in.Edges[len(in.Edges)-1].EdgeType = ""
	c := p.Palette.HA["node-ne1"][0]
	if c.Port != 8443 || c.Backends[0].Port != 443 || c.Backends[0].Address != in.Nodes["node-ru5"].IP {
		t.Fatal("incorrect HAProxy backend")
	}
	in.Edges = append(in.Edges, dcEdge{SourceBlockID: "outside", TargetBlockID: "end"})
	readPalette(t, in, "failed")
}
func TestPaletteHAAgentWireHash(t *testing.T) {
	var req struct {
		Desired       string           `json:"desired_hash"`
		Contributions []haContribution `json:"contributions"`
	}
	if err := json.Unmarshal(contracttest.HAProxyV1Request, &req); err != nil || len(req.Contributions) == 0 || haDigest(req.Contributions) != req.Desired {
		t.Fatal("HAProxy v1 payload mismatch", err)
	}
}

func TestPaletteHAAgentTransaction(t *testing.T) {
	var calls []string
	tx := haTransaction{flow: "f", revision: "r", pending: map[string]map[string]any{}}
	tx.call = func(node, kind string, raw, result any) error {
		calls = append(calls, kind+":"+node)
		if kind == "rollback" {
			return json.Unmarshal([]byte(`{"rolled_back":true}`), result)
		}
		if kind == "apply" && node == "b" {
			return errors.New("fixture")
		}
		data, _ := json.Marshal(map[string]any{"installed": true, "ready": true, "verified": true, "applied_hash": raw.(map[string]any)["desired_hash"], "transaction_token": "test", "rolled_back": true})
		return json.Unmarshal(data, result)
	}
	if tx.start(map[string][]haContribution{"a": {{Block: "one"}}, "b": {{Block: "two"}}}, nil) == nil || tx.finish("rollback") != nil || !reflect.DeepEqual(calls, []string{"status:a", "inspect:a", "status:b", "inspect:b", "apply:a", "apply:b", "rollback:a"}) {
		t.Fatal(calls)
	}
}
func TestPalettePoolRuleIsolation(t *testing.T) {
	in := simplePalette()
	base := balancedPoolInput()
	in.Blocks = append(in.Blocks, base.Blocks[2])
	in.Edges[1].TargetBlockID = "pool-ai"
	pool := base.Pools["grp-ai"]
	pool.Blocks = []dcBlock{pool.Blocks[0], {ID: "rule", Type: "route_rule", Data: map[string]any{"condition_type": "domain", "condition_values": "one.example.org\ntwo.example.org", "enabled": true}}, {ID: "block", Type: "blackhole"}, {ID: "end", Type: "pool_output"}}
	pool.Edges = []dcEdge{{SourceBlockID: "ai-t1", TargetBlockID: "rule"}, {SourceBlockID: "rule", TargetBlockID: "block"}, {SourceBlockID: "ai-t1", TargetBlockID: "end"}}
	in.Pools = map[string]dcPool{"grp-ai": pool}
	p := readPalette(t, in, "compiled")
	if len(p.Profiles) != 2 {
		t.Fatal("transit missing")
	}
	node := "node-ne1"
	merge := func(pr *compiledProfile, cfg map[string]any) (map[string]any, []activeTransitInbound) {
		g, live, _, _, e := buildPerExitNodeConfig(node, in.Nodes[node], pr, cfg, nil, "ae04b420-a48b-4be0-97b5-bc8b537dbd25", false, clientTransportSpec{})
		if e != nil {
			t.Fatal(e)
		}
		return g, live
	}
	raw := in
	raw.Pools = map[string]dcPool{"grp-ai": {Blocks: pool.Blocks[:1]}}
	other := readPalette(t, raw, "compiled")
	g, _ := merge(&other.Profiles[1], nil)
	for i := 0; i < 2; i++ {
		var active []activeTransitInbound
		g, active = merge(&p.Profiles[1], g)
		if len(active) != 2 {
			t.Fatalf("want two separate listeners, got %d", len(active))
		}
		n := 0
		for _, r := range sliceAny(g["routing"].(map[string]any)["rules"]) {
			m := r.(map[string]any)
			if strings.HasPrefix(stringVal(m["outboundTag"]), "graph-") {
				n++
				if len(sliceStrings(m["domain"])) != 2 {
					t.Fatal(m)
				}
			}
		}
		if n != 1 || !slices.ContainsFunc(sliceAny(g["outbounds"]), func(o any) bool { return o.(map[string]any)["protocol"] == "blackhole" }) {
			t.Fatalf("missing/duplicate routing %d", n)
		}
		access := transitAccess{vless: "test"}
		_, _, _, _, e := rebindTransitOutbounds(&p.Profiles[0], &p.Profiles[1], map[string][]activeTransitInbound{node: active}, in.Nodes, &access)
		if e != nil {
			t.Fatal(e)
		}
		for _, x := range access.selected {
			if !strings.Contains(x.tag, "-policy-") {
				t.Fatal("reused direct exit")
			}
		}
	}
	pool.Blocks[1].Data["condition_type"] = "bad"
	readPalette(t, in, "failed")
}
func TestPaletteParkPostgres(t *testing.T) {
	db := engineFixture(t, "proxy_park_items proxy_park_groups secrets haproxy_park_resources nodes")
	api := nativeengine.NewAPIPlane(db, nil)
	var err error
	api.Secrets, err = secretstore.New(db, strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	run := func(method, path, body string) string {
		w := httptest.NewRecorder()
		r := fixtureRequest(method, "connection-units/"+path, body)
		if !api.Handle(w, r) || w.Code != 200 || strings.Contains(w.Body.String(), "hidden-value") {
			t.Fatalf("park %s: %d", path, w.Code)
		}
		return w.Body.String()
	}
	fixtureSQL(t, db, `INSERT INTO nodes(id,project_id,name,ip,domain) VALUES('node-ne1','project','ha','192.0.2.2','ha.example.org')`)
	const haPath = "haproxy-park/resources"
	var ha flowconfig.HAResource
	raw := run("POST", haPath, `{"name":"edge","kind":"instance","spec":{"instance":{"node_id":"node-ne1","address":"ha.example.org","listeners":[{"id":"https","port":8443}]}}}`)
	if json.Unmarshal([]byte(raw), &ha) != nil || ha.ID == "" || ha.Version != 1 || !strings.Contains(run("GET", haPath, ""), ha.ID) {
		t.Fatal("missing HAProxy server")
	}
	pool := run("POST", haPath, `{"name":"front","kind":"pool","spec":{"pool":{"members":[{"instance_id":"`+ha.ID+`","listener_id":"https"}]}}}`)
	var group flowconfig.HAResource
	if json.Unmarshal([]byte(pool), &group) != nil || group.ID == "" {
		t.Fatal("missing HAProxy pool")
	}
	park, versions, err := readPark(t.Context(), db, "project", resourceKeys{"ha:" + group.ID: ""})
	if err != nil || len(park.HA) != 2 || versions["ha:"+ha.ID] != "1" {
		t.Fatal("pool member not loaded", err)
	}
	run("PUT", haPath+"/"+ha.ID, raw)
	_, current, err := readPark(t.Context(), db, "project", versions)
	if err != nil || current["ha:"+ha.ID] != "2" || (palettePlan{Resources: versions}).checkVersions(current) == nil {
		t.Fatal("stale pool", err)
	}

	r := run("POST", "proxy-park/items", `{"name":"ex","proxy_type":"http","address":"edge.example.org","port":8080,"username":"fixture","password":"hidden-value"}`)
	var item flowconfig.Proxy
	if json.Unmarshal([]byte(r), &item) != nil || item.ID == "" || !item.Credentials {
		t.Fatal("save failed")
	}
	if !strings.Contains(run("GET", "proxy-park/items", ""), item.ID) {
		t.Fatal("not in inventory")
	}
	in := simplePalette()
	in.Blocks = append(in.Blocks, dcBlock{ID: "proxy", Type: "external_proxy", Data: map[string]any{"proxy_park_item_id": item.ID}})
	in.Edges[1].TargetBlockID = "proxy"
	ctx := context.Background()
	in.Park, in.ResourceVersions, err = readPark(ctx, db, "project", graphResources(in))
	if err != nil {
		t.Fatal(err)
	}
	plan := readPalette(t, in, "compiled")
	s := LocalReality{Secrets: api.Secrets}
	var main map[string]any
	for _, profile := range plan.Profiles {
		for _, raw := range sliceAny(profile.Body["outbounds"]) {
			ob := raw.(map[string]any)
			if plan.Palette.ProxyAuth[stringVal(ob["tag"])] == item.ID {
				main = ob
			}
		}
	}
	empty := map[string]any{"address": "edge.example.org", "port": float64(8080)}
	if main == nil || !reflect.DeepEqual(main["settings"], empty) {
		t.Fatal("proxy plan must contain only the flat destination")
	}
	other := cloneMap(main)
	other["settings"] = map[string]any{"servers": []any{empty}, "port": 8080}
	plan.Profiles = append(plan.Profiles, compiledProfile{Body: map[string]any{"outbounds": []any{other}}})
	if s.authorizeOutputs(ctx, "project", &plan, in.Park) == nil || !reflect.DeepEqual(main["settings"], empty) {
		t.Fatal("ambiguous proxy accepted or credentials copied to a rejected plan")
	}
	other["settings"] = map[string]any{"servers": []any{empty}}
	if e := s.authorizeOutputs(ctx, "project", &plan, in.Park); e != nil {
		t.Fatal(e)
	}
	for _, ob := range []map[string]any{main, other} {
		if !reflect.DeepEqual(ob["settings"], map[string]any{
			"address": "edge.example.org", "port": float64(8080), "user": "fixture", "pass": "hidden-value",
		}) {
			t.Fatal("incorrect proxy settings after approval")
		}
	}
	_, v, e := readPark(ctx, db, "other", graphResources(in))
	if e != nil || plan.Palette.checkVersions(v) == nil {
		t.Fatal("cross project")
	}
	fixtureSQL(t, db, "UPDATE proxy_park_items SET enabled=false")
	_, v, e = readPark(ctx, db, "project", graphResources(in))
	if e != nil || plan.Palette.checkVersions(v) == nil {
		t.Fatal("disabled")
	}
}
