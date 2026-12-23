package flowtools

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/flowstore"
	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2-sdk/tcprelay"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func TestRelayDoesNotChangeBridgeProfile(t *testing.T) {
	in := balancedPoolInput()
	direct, _, _ := buildDirectCompilePlan(in)
	const id = "node-ru5"
	n := in.Nodes[id]
	b := tcprelay.Binding{ID: "relay", Target: id, Config: tcprelay.Config{ListenIP: "1.1.1.1", Port: 8443, Limit: 256, TargetIP: n.IP, ServerName: n.Domain}}
	in.Relays = map[string]tcprelay.Binding{id: b}
	in.Configurator.Relays = `{"node-ru5":"relay"}`
	doc, ok, err := buildDirectCompilePlan(in)
	if err != nil || !ok || doc["status"] != "compiled" {
		t.Fatal(err, doc["issues"])
	}
	if direct["revision"] == doc["revision"] || !reflect.DeepEqual(direct["profiles"], doc["profiles"]) {
		t.Fatal("plan must change without changing server profiles")
	}
	raw, _ := json.Marshal(doc)
	var compiled compiledPlanDoc
	if err = json.Unmarshal(raw, &compiled); err != nil || compiled.Relays[id] != b {
		t.Fatal("lost reviewed relay", err)
	}
	pe := pushedEntry{NodeID: id, ProfileUUID: "uuid", InboundUUID: "in", HostAddress: n.Domain, HostPort: 443}
	pe.setRelay(b)
	if pe.NodeID != id || pe.ProfileUUID != "uuid" || pe.InboundUUID != "in" || pe.HostAddress != b.ListenIP || pe.HostPort != 8443 || pe.SNI != n.Domain {
		t.Fatal(pe)
	}
	in.Blocks[1].Data["security"] = "tls"
	doc, _, _ = buildDirectCompilePlan(in)
	if doc["status"] != "failed" {
		t.Fatal("unsupported transport accepted")
	}
}

func TestNativeRelayCompiler(t *testing.T) {
	in := balancedPoolInput()
	direct, _, _ := buildDirectCompilePlan(in)
	const target = "node-ru5"
	n := in.Nodes[target]
	pair := tcprelay.Binding{ID: "relay", Target: target, Config: tcprelay.Config{Backend: "nginx", ListenIP: "1.1.1.1", Port: 8443, Limit: 256, TargetIP: n.IP, ServerName: n.Domain}}
	in.RelayOptions = []tcprelay.Binding{pair}
	in.Blocks = append(in.Blocks, dcBlock{ID: "relay-block", Type: "tcp_relay", Data: map[string]any{"relay_id": pair.ID, "target_id": target, "backend": "nginx"}})
	in.Edges[0].TargetBlockID = "relay-block"
	in.Edges = append(in.Edges, dcEdge{ID: "b", SourceBlockID: "relay-block", TargetBlockID: "entry-1"})
	compile := func(v dcCompileInput, ok bool) map[string]any {
		t.Helper()
		doc, supported, err := buildDirectCompilePlan(v)
		if err != nil || !supported || (doc["status"] == "compiled") != ok {
			t.Fatalf("expected success %v, got %v %v", ok, err, doc["issues"])
		}
		if !ok {
			for _, i := range doc["issues"].([]map[string]any) {
				if i["code"] == "flow.relay_path" && i["block_id"] == "relay-block" {
					return doc
				}
			}
			t.Fatal("missing error on relay", doc["issues"])
		}
		return doc
	}
	good := compile(in, true)
	if good["revision"] == direct["revision"] || !reflect.DeepEqual(direct["profiles"], good["profiles"]) {
		t.Fatal("relay must change delivery without changing the Xray profile")
	}
	var plan compiledPlanDoc
	raw, _ := json.Marshal(good)
	if err := json.Unmarshal(raw, &plan); err != nil || len(plan.RelayPaths) != 1 || plan.RelayPaths[0].Entry != "entry-1" || plan.Relays[target] != pair {
		t.Fatal("missing reviewed path", err)
	}
	for _, change := range []func(*dcCompileInput){
		func(v *dcCompileInput) { v.Edges = v.Edges[1:] },
		func(v *dcCompileInput) { v.Edges = v.Edges[:len(v.Edges)-1] },
		func(v *dcCompileInput) { v.Edges[0].SourceBlockID = "pool-ai" },
		func(v *dcCompileInput) {
			v.Edges = append(v.Edges, dcEdge{SourceBlockID: "gw-1", TargetBlockID: "entry-1"})
		},
		func(v *dcCompileInput) { v.Edges[len(v.Edges)-1].TargetBlockID = "pool-ai" },
		func(v *dcCompileInput) { v.Edges = append(v.Edges, v.Edges[len(v.Edges)-1]) },
		func(v *dcCompileInput) { v.RelayOptions = nil },
		func(v *dcCompileInput) { v.Blocks = append(v.Blocks, dcBlock{ID: "gw2", Type: "gateway_root"}) },
		func(v *dcCompileInput) { v.Edges[0].EdgeType = "branch" },
		func(v *dcCompileInput) { v.Edges[0].Condition = map[string]any{"conditions": []any{"x"}} },
		func(v *dcCompileInput) { v.Edges[0].Condition = map[string]any{"route_mode": "unsupported"} },
		func(v *dcCompileInput) { v.Blocks = append(v.Blocks, v.Blocks[len(v.Blocks)-1]) },
		func(v *dcCompileInput) { v.RelayOptions = append(v.RelayOptions, v.RelayOptions[0]) },
		func(v *dcCompileInput) {
			for i := range v.Blocks {
				if v.Blocks[i].ID == "entry-1" {
					v.Blocks[i].Data["assigned_node_ids"] = []any{target, "node-ne1"}
				}
			}
		},
		func(v *dcCompileInput) {
			for i := range v.Blocks {
				if v.Blocks[i].ID == "entry-1" {
					v.Blocks[i].Data["assigned_node_ids"] = []any{target, 42}
				}
			}
		},
		func(v *dcCompileInput) { v.RelayOptions[0].Backend = "systemd" },
		func(v *dcCompileInput) { v.RelayOptions[0].Target = "node-ne1" },
		func(v *dcCompileInput) { v.Configurator.Relays = `{"node-ru5":"other"}` },
		func(v *dcCompileInput) { v.Blocks = []dcBlock{v.Blocks[len(v.Blocks)-1]} },
	} {
		v := in
		v.Blocks = append([]dcBlock(nil), in.Blocks...)
		for i, b := range v.Blocks {
			v.Blocks[i].Data = cloneMap(b.Data)
		}
		v.Edges = append([]dcEdge(nil), in.Edges...)
		v.RelayOptions = []tcprelay.Binding{pair}
		change(&v)
		compile(v, false)
	}
	in.Blocks[len(in.Blocks)-1].Data["backend"] = "systemd"
	in.RelayOptions[0].Backend = "systemd"
	if doc := compile(in, true); doc["revision"] == good["revision"] {
		t.Fatal("backend missing from revision")
	}
}

func TestRelayGraphRoundTripPostgres(t *testing.T) {
	db := engineFixture(t, "connection_bundles connection_bundle_versions connection_bundle_nodes flow_graphs flow_blocks flow_edges flow_compile_plans core_flow_apply_operations health_unit_status nodes node_ips agents agent_tasks node_config_contributions flow_generated_resources audit_log remnawave_connections system_settings")
	ctx := t.Context()
	api := nativeengine.NewAPIPlane(db, nil)
	if err := flowstore.Ensure(ctx, db); err != nil {
		t.Fatal(err)
	}
	fixtureSQL(t, db, tcprelaystore.Schema)
	fixtureSQL(t, db, `
 INSERT INTO nodes(id,project_id,ip,name,domain,management_mode,status,connection_id,remnawave_node_id) VALUES('bridge','project','5.6.7.8','RU','bridge.example.org','axottle_managed','active','c','remote'),('relay','project','1.1.1.1','WL','','axottle_managed','active','c',NULL);
 UPDATE nodes SET node_type='relay',runtime_mode='systemd_relay',node_port=8443 WHERE id='relay';
 INSERT INTO agents(id,node_id,auth_token_hash,status,last_heartbeat_at) VALUES('a','bridge','h1','online',now()),('b','relay','h2','online',now());
 INSERT INTO connection_bundles(id,project_id,name,status,work_state,active_version_id,draft_version_id)VALUES('flow','project','flow','applied','applied','v','draft');
 INSERT INTO connection_bundle_versions(id,bundle_id,version_number,version_type,graph_snapshot_json) VALUES('draft','flow',1,'draft','{}'),('v','flow',2,'applied','{}');
 INSERT INTO flow_graphs(id,bundle_id,version_id) VALUES('g','flow','draft');
 INSERT INTO flow_blocks(id,bundle_id,graph_id,type,data_json) VALUES('root','flow','g','gateway_root','{}'),('entry','flow','g','entry_node','{"transport":"xhttp","security":"reality","assigned_node_ids":["bridge"],"advanced":{"port":443},"reality":{"dest":"bridge.example.org:443","serverNames":["bridge.example.org"]}}'),('out','flow','g','internet','{}');
 INSERT INTO flow_edges(id,bundle_id,graph_id,source_block_id,target_block_id,edge_type) VALUES('a','flow','g','root','entry','flow'),('b','flow','g','entry','out','flow');
 INSERT INTO node_config_contributions(id,node_id,bundle_id,version_id,profile_role,status,body_fragment_json) VALUES('contrib','bridge','flow','v','entry','active','{"inbounds":[{"port":443,"protocol":"vless","streamSettings":{"network":"xhttp","security":"reality","realitySettings":{"serverNames":["bridge.example.org"]}}}]}');
 INSERT INTO core_tcp_relays VALUES('relay','bridge','1.1.1.1',8443,'5.6.7.8','bridge.example.org',256,'verified',now(),'nginx');
 INSERT INTO axottle_flow_configurator(bundle_id,mode,tcp_relays) VALUES('flow','server_balancer','{"bridge":"relay"}')`)
	const url = "connection-units/flow/"
	call := func(method, path, stamp string, body any, code int) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := fixtureRequest(method, url+path, string(raw))
		req.Header.Set("X-Axottle-Graph-Stamp", stamp)
		w := httptest.NewRecorder()
		if !api.Handle(w, req) || w.Code != code {
			t.Fatalf("%s %s got %d %s", method, path, w.Code, w.Body.String())
		}
		return w
	}
	const stamp = "X-Axottle-Graph-Stamp"
	read := call("GET", "graph", "", nil, 200)
	var graph struct {
		Blocks  []dcBlock `json:"blocks"`
		Edges   []dcEdge  `json:"edges"`
		Version int       `json:"relay_graph_version"`
	}
	if err := json.Unmarshal(read.Body.Bytes(), &graph); err != nil || len(graph.Blocks) != 4 || len(graph.Edges) != 3 {
		t.Fatal(err, read.Body)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM flow_blocks WHERE type='tcp_relay'").Scan(&count); err != nil || count != 0 {
		t.Fatal("read mutated legacy draft", err)
	}
	projected, ok, err := loadDirectCompileInput(ctx, db, "project", "flow")
	if err != nil || !ok {
		t.Fatal(err)
	}
	converted, supported, err := buildDirectCompilePlan(projected)
	if err != nil || !supported || converted["status"] != "compiled" || len(converted["tcp_relay_paths"].(flowconfig.RelayPaths)) != 1 {
		t.Fatal("pre-upgrade route not compiled through graph", err, converted["issues"])
	}
	graph.Version = 1
	saved := call("PUT", "graph", read.Header().Get(stamp), graph, 200)
	call("PUT", "graph", read.Header().Get(stamp), graph, 409)
	call("PUT", "configurator", "", map[string]any{"tcp_relays": map[string]string{}}, 409)
	compile := func() map[string]any {
		t.Helper()
		in, ok, err := loadDirectCompileInput(ctx, db, "project", "flow")
		if err != nil || !ok || in.Configurator.Relays != "" {
			t.Fatal("failed to read native graph", err)
		}
		plan, ok, err := buildDirectCompilePlan(in)
		if err != nil || !ok || plan["status"] != "compiled" {
			t.Fatal(err, plan["issues"])
		}
		return plan
	}
	doc := compile()
	paths := doc["tcp_relay_paths"].(flowconfig.RelayPaths)
	if len(paths) != 1 || paths[0].Backend != "nginx" {
		t.Fatal(paths)
	}
	raw, _ := json.Marshal(doc)
	fixtureSQL(t, db, `INSERT INTO flow_compile_plans(id,bundle_id,version_id,summary_json)VALUES('pid','flow','draft',$1::jsonb)`, string(raw))
	if _, ok := loadLatestCompilePlanJSON(ctx, db, "project", "flow"); !ok {
		t.Fatal("valid native cache rejected")
	}
	fixtureSQL(t, db, `UPDATE core_tcp_relays SET backend='systemd'`)
	if _, ok := loadLatestCompilePlanJSON(ctx, db, "project", "flow"); ok {
		t.Fatal("stale backend cache accepted")
	}
	if _, err := flowstore.ResolveRelayPaths(ctx, db, "project", paths, ""); err == nil {
		t.Fatal("apply accepted a different service")
	}
	fixtureSQL(t, db, `UPDATE core_tcp_relays SET backend='nginx';
 UPDATE connection_bundle_versions SET graph_snapshot_json=(SELECT graph_snapshot_json FROM connection_bundle_versions WHERE id='draft') WHERE id='v'`)
	// A newly dropped listener is a legal draft before either wire or
	// the entry even exists. On reload its preset must still be editable.
	free := graph
	free.Blocks = []dcBlock{{ID: "root", Type: "gateway_root", Data: map[string]any{}}, {ID: "fresh", Type: "tcp_relay", Status: "incomplete", Data: map[string]any{"backend": "nginx"}}}
	free.Edges = nil
	saved = call("PUT", "graph", saved.Header().Get(stamp), free, 200)
	var draft struct {
		Blocks []dcBlock `json:"blocks"`
		Edges  []dcEdge  `json:"edges"`
	}
	rawDraft := call("GET", "graph", "", nil, 200)
	if err := json.Unmarshal(rawDraft.Body.Bytes(), &draft); err != nil || len(draft.Blocks) != 2 || len(draft.Edges) != 0 {
		t.Fatal("free block did not round trip", err)
	}
	for _, b := range draft.Blocks {
		if b.ID == "fresh" && (b.Status != "incomplete" || b.Data["backend"] != "nginx") {
			t.Fatal(b)
		}
	}
	var inventory struct {
		Options []tcprelay.Binding `json:"listeners"`
		CanEdit bool               `json:"can_edit"`
		Project string             `json:"project_id"`
	}
	if err := json.Unmarshal(call("GET", "resources", "", nil, 200).Body.Bytes(), &inventory); err != nil || !inventory.CanEdit || inventory.Project != "project" || len(inventory.Options) != 1 || inventory.Options[0].ID != "relay" {
		t.Fatal("project resources", err, inventory)
	}
	if strings.Contains(call("GET", "configurator?relay_scope=project", "", nil, 200).Body.String(), "relay_options") {
		t.Fatal("configurator is not a resource store")
	}
	fail := func(id string) {
		t.Helper()
		in, ok, err := loadDirectCompileInput(ctx, db, "project", "flow")
		if err != nil || !ok {
			t.Fatal(err)
		}
		plan, ok, err := buildDirectCompilePlan(in)
		if !ok || err != nil || plan["status"] != "failed" {
			t.Fatal("unexpected success", err, plan["status"])
		}
		for _, issue := range plan["issues"].([]map[string]any) {
			if issue["code"] == "flow.relay_path" && issue["block_id"] == id {
				return
			}
		}
		t.Fatal(plan["issues"])
	}
	fail("fresh")
	fixtureSQL(t, db, `INSERT INTO flow_generated_resources(id,bundle_id,version_id,resource_type,resource_id,metadata_json) VALUES('relayed','flow','v','remnawave_config_profile','prof','{"node_id":"bridge","tcp_relay_id":"relay"}')`)
	detached := graph
	detached.Blocks = graph.Blocks[:3]
	detached.Edges = graph.Edges[1:2]
	saved = call("PUT", "graph", saved.Header().Get(stamp), detached, 200)
	fail("entry")
	saved = call("PUT", "graph", saved.Header().Get(stamp), graph, 200)
	compile()
	graph.Blocks = graph.Blocks[:3]
	graph.Edges = graph.Edges[:2]
	graph.Edges[0].TargetBlockID = "entry"
	graph.Version = 0
	call("PUT", "graph", saved.Header().Get(stamp), graph, 409)
	graph.Version = 1
	call("PUT", "graph", saved.Header().Get(stamp), graph, 200)
	if _, ok := loadLatestCompilePlanJSON(ctx, db, "project", "flow"); ok {
		t.Fatal("cached relay survived removal")
	}
	if len(compile()["tcp_relay_paths"].(flowconfig.RelayPaths)) != 0 {
		t.Fatal("direct lost")
	}
	call("POST", "discard-draft", "", map[string]string{}, 200)
	if !reflect.DeepEqual(compile()["tcp_relay_paths"], paths) {
		t.Fatal("restored a different relay path")
	}
}
