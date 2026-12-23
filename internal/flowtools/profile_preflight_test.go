package flowtools

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestEntryConflictBeforeWrites(t *testing.T) {
	_, n, _, _, live := starterFixture()
	g := &profileGuard{live: remnaConfigProfile{Config: live, Inbounds: []remnaInboundRef{{"current", "entry-test"}}}}
	g.node.ConfigProfile.ActiveInbounds = g.live.Inbounds
	before := cloneMap(live)
	for _, tc := range []struct {
		network, security string
		port              int
		fail              bool
	}{{"raw", "tls", 443, true}, {"xhttp", "tls", 443, true}, {"raw", "reality", 443, true}, {"xhttp", "reality", 443, false}, {"splithttp", "reality", 443, false}, {"raw", "tls", 8443, false}} {
		wanted, _ := buildEntryInbound("entry-next", map[string]any{"transport": tc.network, "security": tc.security}, n, "")
		err := checkEntryMerge(g, n, wanted, tc.port)
		if (err != nil) != tc.fail {
			t.Fatalf("%v: %v", tc, err)
		}
		if err != nil && (!strings.Contains(err.Error(), "TCP/443") || !strings.Contains(err.Error(), "XHTTP + REALITY")) {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(before, cloneMap(live)) {
		t.Fatal("preflight changed live listener")
	}
	g.node.ConfigProfile.ActiveInbounds = nil
	if err := checkEntryMerge(g, n, cloneMap(sliceAny(live["inbounds"])[0]), 443); err == nil {
		t.Fatal("reused disabled listener")
	}
}

func TestPlanReportsBothConflictsAndUnmanagedExit(t *testing.T) {
	db := engineFixture(t, "nodes connection_bundles flow_generated_resources remnawave_connections core_flow_apply_operations")
	fixtureSQL(t, db, `ALTER TABLE core_flow_apply_operations ADD COLUMN IF NOT EXISTS confirmed_profiles jsonb NOT NULL DEFAULT '{}'::jsonb`)
	_, _, _, _, cfg := starterFixture()
	n := remnaNode{UUID: "remote"}
	n.ConfigProfile.ActiveConfigProfileUUID = "managed"
	n.ConfigProfile.ActiveInbounds = []remnaInboundRef{{"one", "entry-test"}}
	p := remnaConfigProfile{UUID: "managed", Name: "axottle-entry-test", Config: cfg, Inbounds: n.ConfigProfile.ActiveInbounds}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("mutation during plan")
		}
		var res any
		switch r.URL.Path {
		case "/api/nodes/A", "/api/nodes/B", "/api/nodes/exit":
			remote := n
			remote.UUID = strings.TrimPrefix(r.URL.Path, "/api/nodes/")
			res = remote
		case "/api/config-profiles/managed":
			res = p
		default:
			t.Error(r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{"response": res})
	}))
	defer srv.Close()
	fixtureSQL(t, db, `INSERT INTO remnawave_connections(id,name,api_url,api_token_encrypted,project_id) VALUES('conn','local',$1,'fixture','project')`, srv.URL)
	fixtureSQL(t, db, `INSERT INTO connection_bundles(id,name,project_id,active_version_id) VALUES('owner','Existing','project','ver')`)
	nodes := map[string]nodeMeta{}
	pr := compiledProfile{Role: "entry", InboundBlockIDs: map[string]string{}, InboundNodeIDs: map[string][]string{}, Body: map[string]any{}}
	var ins []any
	for i, id := range []string{"A", "B", "exit"} {
		nodes[id] = nodeMeta{ID: id, Name: id, RemnawaveNodeID: id}
		fixtureSQL(t, db, `INSERT INTO nodes(id,project_id,name,ip,remnawave_node_id,connection_id,management_mode,status) VALUES($1,'project',$1,$2,$1,'conn','axottle_managed','active')`, id, []string{"192.0.2.1", "192.0.2.2", "192.0.2.3"}[i])
		if id == "exit" {
			continue
		}
		fixtureSQL(t, db, `INSERT INTO flow_generated_resources(id,bundle_id,version_id,resource_type,resource_id,ownership,metadata_json) VALUES($1,'owner','ver','remnawave_config_profile','managed','managed_by_flow_builder',jsonb_build_object('node_id',$1::text,'connection_id','conn'))`, id)
		entry, _ := buildEntryInbound(id, map[string]any{"transport": "tcp", "security": "tls"}, nodes[id], "")
		ins = append(ins, entry)
		pr.InboundBlockIDs[id] = "block-" + id
		pr.InboundNodeIDs[id] = []string{id}
		pr.NodeIDs = append(pr.NodeIDs, id)
	}
	pr.Body["inbounds"] = ins
	exit := compiledProfile{Role: "transit", NodeIDs: []string{"exit"}, InboundBlockIDs: map[string]string{"t": "parent/pool/member"}, InboundNodeIDs: map[string][]string{"t": {"exit"}}, Body: map[string]any{"inbounds": []any{map[string]any{"tag": "t"}}}}
	s := LocalReality{Database: db}
	doc := map[string]any{"status": "compiled"}
	plan := compiledPlanDoc{BundleID: "new", Profiles: []compiledProfile{pr, exit}}
	s.planBindings(fixtureRequest("POST", "connection-units/new/compile", "{}"), nil, "project", nodes, doc, &plan)
	issues, _ := doc["issues"].([]map[string]any)
	if doc["status"] != "failed" || len(issues) != 3 {
		t.Fatal(doc)
	}
	for i, id := range []string{"block-A", "block-B", "parent"} {
		if issues[i]["block_id"] != id || i < 2 && issues[i]["code"] != "flow.entry_port_conflict" || i == 2 && issues[i]["code"] != "flow.profile_conflict" {
			t.Fatal(issues)
		}
	}
}

func TestInterruptedProfileProof(t *testing.T) {
	db := engineFixture(t, "core_flow_apply_operations nodes connection_bundles flow_generated_resources")
	fixtureSQL(t, db, `ALTER TABLE core_flow_apply_operations ADD COLUMN IF NOT EXISTS confirmed_profiles jsonb NOT NULL DEFAULT '{}'::jsonb;
 INSERT INTO nodes(id,project_id,name,ip,remnawave_node_id,connection_id,management_mode,status) VALUES('node','project','Exit','192.0.2.1','remote','conn','axottle_managed','active')`)
	_, meta, n, p, config := starterFixture()
	p.UUID = "new"
	p.Name = "axottle-entry-test"
	p.Config = config
	p.Inbounds = []remnaInboundRef{{"active", "entry-test"}}
	n.ConfigProfile.ActiveConfigProfileUUID = p.UUID
	n.ConfigProfile.ActiveInbounds = p.Inbounds
	ctx := context.Background()
	j := &profileJournal{db, "project", "conn", "flow", "plan"}
	g := &profileGuard{node: n, live: p, meta: meta}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/config-profiles/new" {
			t.Error("Unexpected write or profile")
		}
		json.NewEncoder(w).Encode(map[string]any{"response": p})
	}))
	defer srv.Close()
	rw := &remnawaveClient{base: srv.URL, http: srv.Client(), journal: j}
	guard := func(want bool) {
		t.Helper()
		_, e := rw.guardBinding(ctx, db, "project", "conn", meta, n, "entry")
		if (e == nil) != want {
			t.Fatalf("expected %v, got %v", want, e)
		}
	}
	start := func(plan, revision, graph string) error {
		_, _, e := recordApplyIntent(ctx, db, "project", "flow", plan, revision, "draft", graph)
		return e
	}
	if e := start("plan", "rev", "{}"); e != nil {
		t.Fatal(e)
	}
	guard(false)
	if e := j.confirm(ctx, meta.ID, g); e != nil {
		t.Fatal(e)
	}
	guard(true)
	changed := *g
	changed.live.Name = "axottle-entry-another"
	if e := j.forgetReverted(ctx, changed); e != nil {
		t.Fatal(e)
	}
	guard(true)
	if e := j.forgetReverted(ctx, *g); e != nil {
		t.Fatal(e)
	}
	guard(false)
	if e := j.confirm(ctx, meta.ID, g); e != nil {
		t.Fatal(e)
	}
	guard(true)
	if !errors.Is(start("other", "rev2", "{}"), sql.ErrNoRows) || !errors.Is(start("other", "rev", `{"different":true}`), sql.ErrNoRows) {
		t.Fatal("replaced a different pending plan")
	}
	if e := start("fresh", "rev", "{}"); e != nil {
		t.Fatal(e)
	}
	j.plan = "fresh"
	guard(true)
	j.flow = "different"
	guard(false)
	j.flow = "flow"
	p.Config["routing"] = map[string]any{"changed": true}
	guard(false)
	delete(p.Config, "routing")
	fixtureSQL(t, db, "UPDATE core_flow_apply_operations SET status='interrupted'")
	guard(true)
	fixtureSQL(t, db, "UPDATE core_flow_apply_operations SET status='applied'")
	guard(false)
}

func TestFirstTransitKeepsSite(t *testing.T) {
	x, meta, n, _, _ := starterFixture()
	x.Transit = true
	g := &profileGuard{node: n, meta: meta, starter: &x}
	in := map[string]any{"tag": "exit-node-2053-direct", "protocol": "vless", "port": 2053}
	config := map[string]any{"inbounds": []any{in}}
	if !g.canReplace(config) {
		t.Fatal("verified exit rejected")
	}
	for _, p := range []int{443, 1234, 0} {
		in["port"] = p
		if g.canReplace(config) {
			t.Fatal("unsafe replacement")
		}
	}
	in["port"] = 2053
	in["tag"] = "entry-other"
	if g.canReplace(config) {
		t.Fatal("wrong role")
	}
}

func TestReboundExitAfterPartialApply(t *testing.T) {
	n := nodeMeta{ID: "node", Name: "Exit", Domain: "new.example", formerSite: "old.example"}
	data := map[string]any{"reality": map[string]any{"serverNames": []any{"old.example"}, "dest": "old.example:443"}}
	oldData := cloneMap(data)
	effective, ok := currentTransitSite(data, n)
	if !ok || !reflect.DeepEqual(oldData, data) {
		t.Fatal("did not preserve graph")
	}
	_, in, _ := buildTransitPair("out", "transit-t", effective, n, "", "")
	_, prior, _ := buildTransitPair("out", "exit-Exit-2053-direct", data, n, "", "")
	if realityTargetOf(in) != "new.example:443" || realityTargetOf(prior) != "old.example:443" {
		t.Fatal("stale site in plan")
	}
	cfg := map[string]any{"inbounds": []any{prior}}
	g := &profileGuard{live: remnaConfigProfile{Config: cfg}}
	if realityTargetOf(cloneMap(sliceAny(pendingExitConfig(g, n)["inbounds"])[0])) != "old.example:443" {
		t.Fatal("changed committed profile")
	}
	g.pending = true
	next := pendingExitConfig(g, n)
	if realityTargetOf(cloneMap(sliceAny(next["inbounds"])[0])) != "new.example:443" || realityTargetOf(prior) != "old.example:443" {
		t.Fatal("incorrect recovery")
	}
	profile := &compiledProfile{Role: "transit", NodeIDs: []string{"node"}, Body: map[string]any{"inbounds": []any{in}}, InboundNodeIDs: map[string][]string{"transit-t": {"node"}}}
	merged, _, _, _, err := buildPerExitNodeConfig("node", n, profile, next, nil, "12345678-aaaa-bbbb-cccc-ddeeff001122", true, clientTransportSpec{Network: "xhttp", SettingsKey: "xhttpSettings"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(merged)
	if len(sliceAny(merged["inbounds"])) != 2 || strings.Contains(string(raw), "old.example") || !strings.Contains(string(raw), "new.example:443") {
		t.Fatal("recovered client/exit chain uses stale SNI or target")
	}
	for _, target := range []string{"old.example:8443", "another.example:443", "127.0.0.1:8443"} {
		data["reality"].(map[string]any)["dest"] = target
		if _, ok := currentTransitSite(data, n); ok {
			t.Fatal("overrode custom target")
		}
	}
}
