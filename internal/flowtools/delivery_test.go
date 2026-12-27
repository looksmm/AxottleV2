package flowtools

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/flowstore"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2/internal/geoassets"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func TestLeastPingAcrossDelivery(t *testing.T) {
	in := balancedPoolInput()
	in.Bundle.BalancerSettings["strategy"] = map[string]any{"type": "leastPing", "settings": map[string]any{"expected": 2, "maxRTT": "1s"}}
	for _, mode := range []string{ConfiguratorModeInjectHosts, ConfiguratorModeInjectHostsRelays, ConfiguratorModeServerBalancer} {
		in.Configurator.Mode = mode
		doc, ok, err := buildDirectCompilePlan(in)
		if !ok || err != nil || doc["status"] != "compiled" {
			t.Fatal(mode, err)
		}
		raw, _ := json.Marshal(doc)
		var plan compiledPlanDoc
		if err := json.Unmarshal(raw, &plan); err != nil {
			t.Fatal(err)
		}
		check := func(body map[string]any, count int, probes []string) {
			t.Helper()
			bals := sliceAny(body["routing"].(map[string]any)["balancers"])
			if len(bals) != count {
				t.Fatal(mode, "balancers", len(bals))
			}
			for _, val := range bals {
				b := val.(map[string]any)
				if !reflect.DeepEqual(b["strategy"], map[string]any{"type": "leastPing"}) {
					t.Fatalf("%s stale strategy %v", mode, b)
				}
				for _, selector := range sliceStrings(b["selector"]) {
					if !slices.Contains(probes, selector) {
						t.Fatalf("%s missing probe %s in %v", mode, selector, probes)
					}
				}
			}
		}
		server := plan.Profiles[0].Body
		burst := server["burstObservatory"].(map[string]any)
		if burst["pingConfig"].(map[string]any)["timeout"] != "3s" || server["observatory"] != nil {
			t.Fatal("server probe changed")
		}
		check(server, 2, sliceStrings(burst["subjectSelector"]))
		if mode != ConfiguratorModeServerBalancer {
			count := 2
			if mode == ConfiguratorModeInjectHosts {
				count = 4
			}
			client := doc["balancer_template"].(map[string]any)["body"].(map[string]any)
			obs := client["observatory"].(map[string]any)
			if client["burstObservatory"] != nil || obs["probeInterval"] != "60s" || obs["enableConcurrency"] != false {
				t.Fatal("expected serial client probes", obs)
			}
			check(client, count, sliceStrings(obs["subjectSelector"]))
		}
	}
}

func TestClientTemplatePreviewAndApply(t *testing.T) {
	testTemplateDelivery(t, nil)
}

func TestClientGeminiMatchers(t *testing.T) {
	other := []string{"domain:example.org", "geosite:private"}
	if got := sliceStrings(clientAIDomains(other)); !slices.Equal(got, other) {
		t.Fatal("unrelated domains changed", got)
	}
	for _, input := range []string{"domain:google.com", "geosite:google-gemini", "geosite:GOOGLE-GEMINI"} {
		src := []string{"domain:example.org", input, "domain:gemma.ai", "geosite:private"}
		got := sliceStrings(clientAIDomains(src))
		if !slices.Equal(src, []string{"domain:example.org", input, "domain:gemma.ai", "geosite:private"}) {
			t.Fatal("mutated source rule")
		}
		seen := map[string]bool{}
		for _, d := range got {
			if seen[d] || strings.EqualFold(d, "geosite:google-gemini") {
				t.Fatalf("duplicate or nonportable matcher %q", d)
			}
			seen[d] = true
		}
		for _, d := range []string{"domain:example.org", "geosite:private", "domain:gemma.ai", "domain:gemini.google.com", "domain:notebooklm.google", "full:cloudcode-pa.googleapis.com", "full:waa-pa.clients6.google.com"} {
			if !seen[d] {
				t.Fatalf("missing matcher %q for %q", d, input)
			}
		}
	}
}

func TestGeoTemplatePreviewAndApply(t *testing.T) {
	p := geoassets.Recommended()
	p.Tag = "202612121847"
	testTemplateDelivery(t, &p)
}

func testTemplateDelivery(t *testing.T, geo *geoassets.Policy) {
	in := balancedPoolInput()
	in.GeoDirect = geo
	in.Bundle.BalancerSettings["strategy"] = map[string]any{"type": "leastLoad", "settings": map[string]any{"expected": 2, "maxRTT": "2s", "tolerance": 0.4}}
	for _, mode := range []string{ConfiguratorModeInjectHosts, ConfiguratorModeInjectHostsRelays, ConfiguratorModeServerBalancer} {
		t.Run(mode, func(t *testing.T) {
			in.Configurator.Mode = mode
			doc, ok, err := buildDirectCompilePlan(in)
			if err != nil || !ok || doc["status"] != "compiled" {
				t.Fatal("compile", err)
			}
			raw, _ := json.Marshal(doc)
			var plan compiledPlanDoc
			if err := json.Unmarshal(raw, &plan); err != nil {
				t.Fatal(err)
			}
			e, tr := &plan.Profiles[0], &plan.Profiles[1]
			summary := doc["balancer_template"].(map[string]any)
			if summary["name"] != clientTemplateName(in.Bundle.ID, mode) {
				t.Fatal("template name mismatch")
			}
			template := summary["body"].(map[string]any)
			if mode == ConfiguratorModeServerBalancer {
				if !reflect.DeepEqual(template, buildServerTemplate(plan.GeoDirect)) {
					t.Fatal("unexpected client balancer in server mode")
				}
				return
			}
			settings := bundleBalancerSettings{Strategy: in.Bundle.BalancerSettings["strategy"].(map[string]any), PingConfig: in.Bundle.BalancerSettings["pingConfig"].(map[string]any)}
			spec := extractEntryClientTransport(e)
			exits := map[string][]activeTransitInbound{}
			for _, node := range tr.NodeIDs {
				_, list, _, _, err := buildPerExitNodeConfig(node, in.Nodes[node], tr, nil, nil, "11111111-2222-4333-8444-555555555555", mode == ConfiguratorModeInjectHosts, spec)
				if err != nil {
					t.Fatal(err)
				}
				for i := range list {
					list[i].ProfileUUID = node
					list[i].InboundUUID = list[i].Tag
				}
				exits[node] = list
			}
			// The two inbounds on one node have the same port and SNI. Model a
			// credential rotation so the role must come from the compiled pool.
			for _, out := range sliceAny(e.Body["outbounds"]) {
				o := out.(map[string]any)
				if o["protocol"] == "vless" {
					o["streamSettings"].(map[string]any)["realitySettings"].(map[string]any)["shortId"] = "<auto>"
				}
			}
			access := &transitAccess{vless: "11111111-2222-4333-8444-555555555555"}
			outs, rules, bals, _, err := rebindTransitOutbounds(e, tr, exits, in.Nodes, access)
			if err != nil {
				t.Fatal(err)
			}
			if applied := applyBundleBalancerStrategy(bals, settings); !reflect.DeepEqual(applied, bals) {
				t.Fatal("Apply changed compiled server strategy", applied, bals)
			}
			for _, v := range bals {
				b := v.(map[string]any)
				if len(sliceStrings(b["selector"])) > 1 && !reflect.DeepEqual(b["strategy"], cloneMap(settings.Strategy)) {
					t.Fatal("pool overrode Flow strategy", b)
				}
			}
			topo := extractInjectTopology(e, outs, rules, bals, exits, in.Nodes, []injectRelayTarget{{NodeID: "node-ru5"}}, spec, buildExitRouteMap(in.Bundle.ID, outs), access.selected)
			if len(topo.PrimaryExits) != 2 || len(topo.AIExits) != 1 || !topo.AIExits[0].IsWarp {
				t.Fatalf("incorrect split: %d / %d", len(topo.PrimaryExits), len(topo.AIExits))
			}
			for _, ex := range topo.PrimaryExits {
				if ex.IsWarp {
					t.Fatal("primary exit bound to WARP")
				}
			}
			published := buildInjectTemplate(in.Bundle.ID, mode, topo, settings, plan.GeoDirect)
			if !reflect.DeepEqual(template, published) {
				t.Fatal("client preview differs from Apply")
			}
			pre := template["burstObservatory"].(map[string]any)
			if pre["pingConfig"].(map[string]any)["timeout"] != "3s" {
				t.Fatal("custom probe timeout lost")
			}
			expected := map[string]string{"axo-primary": "R", "axo-ai": "AI_R"}
			if mode == ConfiguratorModeInjectHosts {
				expected = map[string]string{"axo-primary": "axo-to-reserve", "axo-ai": "axo-ai-to-reserve", "axo-reserve": "R", "axo-ai-reserve": "AI_R"}
			}
			routing := template["routing"].(map[string]any)
			foundAI := false
			for _, v := range sliceAny(routing["rules"]) {
				rule := v.(map[string]any)
				if rule["ruleTag"] == "AXO-CLIENT-AI" {
					domains := sliceStrings(rule["domain"])
					foundAI = rule["balancerTag"] == "axo-ai" && slices.Contains(domains, "domain:gemini.google.com") && slices.Contains(domains, "domain:gemma.ai") && !slices.Contains(domains, "geosite:google-gemini")
				}
			}
			if !foundAI {
				t.Fatal("missing portable Gemini routing to AI pool")
			}
			for _, v := range sliceAny(routing["balancers"]) {
				b := v.(map[string]any)
				name := stringVal(b["tag"])
				target := expected[name]
				if target == "" {
					t.Fatal(name)
				}
				if !strings.HasPrefix(target, "axo-") {
					target = injectTagPrefix(in.Bundle.ID, target)
				}
				if b["fallbackTag"] != target {
					t.Fatalf("%s escaped its own group: %v", name, b)
				}
				if !strings.Contains(name, "-ai") && !reflect.DeepEqual(b["strategy"], cloneMap(settings.Strategy)) {
					t.Fatalf("lost leastLoad settings: %+v", b)
				}
				delete(expected, name)
			}
			if len(expected) != 0 {
				t.Fatal("missing groups", expected)
			}
		})
	}
}

func TestProjectDeliveryPresets(t *testing.T) {
	db := engineFixture(t, "connection_bundles connection_bundle_nodes node_config_contributions health_unit_status core_flow_apply_operations flow_compile_plans")
	fixtureSQL(t, db, `INSERT INTO projects(id,name) VALUES ('other','Other');
 INSERT INTO connection_bundles(id,project_id,name,draft_version_id,active_version_id,internal_squad_id,balancer_settings_json)
 VALUES ('a','project','A','draft','active','squad-a','{"strategy":{"type":"leastPing"},"pingConfig":{"sampling":6,"timeout":"9s","interval":"45s","httpMethod":"GET","destination":"https://test.example/path","connectivity":"https://test.example/check"}}'),
 ('b','project','B','draft','active','squad-b','{}'), ('c','other','C','draft','active','squad-c','{}')`)
	api := nativeengine.NewAPIPlane(db, nil)
	call := func(flow, project, body string, want int) map[string]any {
		t.Helper()
		method := "PUT"
		if body == "" {
			method = "GET"
		}
		req := fixtureRequest(method, "connection-units/"+flow+"/configurator", body)
		req.Header.Set("X-Axottle-Project", project)
		w := httptest.NewRecorder()
		if !api.Handle(w, req) || w.Code != want {
			t.Fatalf("preset %s status %d: %s", body, w.Code, w.Body)
		}
		var data map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	saved := call("a", "project", `{"mode":"inject_hosts_relays","fingerprint":"safari","disable_xhttp_ping":true}`, 200)
	if saved["disable_xhttp_ping"] != true || call("a", "project", `{"fingerprint":"safari"}`, 200)["disable_xhttp_ping"] != true {
		t.Fatal("old selector lost the XHTTP preference")
	}
	call("a", "project", `{"disable_xhttp_ping":"false"}`, 400)
	call("a", "project", `{"preset":{"action":"recommend"},"disable_xhttp_ping":false}`, 400)
	create := `{"preset":{"action":"create","name":"Рабочий"}}`
	apply := `{"preset":{"action":"apply","name":"Рабочий"}}`
	call("a", "project", create, 200)
	call("a", "project", create, 409)
	call("a", "project", `{"preset":{"action":"create","name":" "}}`, 400)
	call("c", "other", apply, 404)
	if got := call("c", "other", "", 200); len(sliceAny(got["presets"])) != 0 {
		t.Fatal("project leak")
	}
	call("b", "project", `{"mode":"server_balancer","preset":{"action":"apply","name":"Рабочий"}}`, 400)
	fixtureSQL(t, db, `UPDATE connection_bundles SET status='applied',work_state='applied' WHERE id='b'`)
	data := call("b", "project", apply, 200)
	var dirty bool
	if err := db.QueryRow("SELECT status='ready_to_apply' AND work_state='dirty' FROM connection_bundles WHERE id='b'").Scan(&dirty); err != nil || !dirty {
		t.Fatal("unpublished settings shown as applied", err)
	}
	for _, key := range []string{"mode", "fingerprint", "balancer_settings", "disable_xhttp_ping"} {
		if !reflect.DeepEqual(data[key], saved[key]) {
			t.Fatalf("not restored: %s", key)
		}
	}
	fixtureSQL(t, db, `UPDATE connection_bundles SET status='applied',work_state='applied',
 balancer_settings_json=jsonb_set(balancer_settings_json,'{strategy}','{"type":"leastLoad","settings":{"maxRTT":"2s"}}') WHERE id='b'`)
	switched := call("b", "project", `{"preset":{"action":"least_ping"}}`, 200)
	for _, key := range []string{"mode", "fingerprint", "disable_xhttp_ping", "balancer_settings"} {
		if !reflect.DeepEqual(switched[key], saved[key]) {
			t.Fatal("strategy-only switch", key, switched[key])
		}
	}
	if err := db.QueryRow("SELECT status='ready_to_apply' AND work_state='dirty' FROM connection_bundles WHERE id='b'").Scan(&dirty); err != nil || !dirty {
		t.Fatal("strategy change was not marked dirty", err)
	}
	recommended := call("b", "project", `{"preset":{"action":"recommend"}}`, 200)
	if !reflect.DeepEqual(recommended["balancer_settings"].(map[string]any)["strategy"], map[string]any{"type": "leastPing"}) {
		t.Fatal("wrong recommendation")
	}
	if recommended["disable_xhttp_ping"] != false || recommended["mode"] != "inject_hosts" || recommended["fingerprint"] != "firefox" || !reflect.DeepEqual(recommended["balancer_settings"], recommended["recommended"].(map[string]any)["balancer_settings"]) {
		t.Fatal("incomplete recommendation")
	}
	call("b", "project", `{"preset":{"action":"update","name":"Рабочий"}}`, 200)
	data = call("a", "project", apply, 200)
	if data["disable_xhttp_ping"] != false || !reflect.DeepEqual(data["balancer_settings"], recommended["balancer_settings"]) {
		t.Fatal("update lost")
	}
	call("a", "project", `{"preset":{"action":"delete","name":"Рабочий"}}`, 200)
	call("a", "project", apply, 404)
	w := httptest.NewRecorder()
	flowstore.Serve(w, fixtureRequest("PUT", "x", create), db, "project", "a", false)
	if w.Code != 403 {
		t.Fatal("preset mutation allowed without edit")
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM connection_bundles WHERE active_version_id='active' AND draft_version_id='draft' AND internal_squad_id='squad-'||id`).Scan(&count); err != nil || count != 3 {
		t.Fatal("preset modified identity", err)
	}
}

func TestDeliveryRejectsIncompleteBindingsBeforeHostWrites(t *testing.T) {
	// A nil client makes any accidental remote write fail this test.
	for _, topo := range []injectTopology{
		{},
		{Relays: []injectRelayTarget{{NodeID: "entry"}}, missingBindings: []string{"missing"}},
		{Relays: []injectRelayTarget{{NodeID: "entry"}}, missingTransports: []string{"raw-only"}},
	} {
		if _, _, err := reconcileConfiguratorClientDelivery(t.Context(), nil, nil, "flow", ConfiguratorModeInjectHosts, bundleMeta{}, nil, topo, clientTransportSpec{Network: "xhttp"}); err == nil {
			t.Fatal("partial client template accepted")
		}
	}
}

func TestDeliveryCacheRequiresCurrentBalancer(t *testing.T) {
	db := engineFixture(t, "connection_bundles flow_compile_plans flow_graphs")
	fixtureSQL(t, db, `INSERT INTO connection_bundles(id,project_id,name,draft_version_id,balancer_settings_json)
 VALUES ('flow','project','Demo','draft','{"strategy":{"type":"leastLoad"}}');
 INSERT INTO flow_compile_plans(id,bundle_id,version_id,summary_json)
 VALUES ('id','flow','draft','{"compiler":"direct-go","delivery_version":2,"configurator":{"mode":"inject_hosts"},"bundle_snapshot":{"balancer_settings":{"strategy":{"type":"leastLoad"}}}}')`)
	if _, ok := loadLatestCompilePlanJSON(t.Context(), db, "project", "flow"); ok {
		t.Fatal("returned a cached plan from before transit account verification")
	}
	fixtureSQL(t, db, `UPDATE flow_compile_plans SET summary_json=jsonb_set(summary_json,'{delivery_version}','4'::jsonb) WHERE id='id'`)
	if _, ok := loadLatestCompilePlanJSON(t.Context(), db, "project", "flow"); ok {
		t.Fatal("reused a plan containing implicit regional Direct routes")
	}
	fixtureSQL(t, db, `UPDATE flow_compile_plans SET summary_json=jsonb_set(summary_json,'{delivery_version}','5'::jsonb) WHERE id='id'`)
	if _, ok := loadLatestCompilePlanJSON(t.Context(), db, "project", "flow"); ok {
		t.Fatal("reused a plan with implicit push notification bypasses")
	}
	fixtureSQL(t, db, `UPDATE flow_compile_plans SET summary_json=jsonb_set(summary_json,'{delivery_version}','6'::jsonb) WHERE id='id'`)
	if _, ok := loadLatestCompilePlanJSON(t.Context(), db, "project", "flow"); ok {
		t.Fatal("reused a plan requiring the client's GOOGLE-GEMINI section")
	}
	fixtureSQL(t, db, `UPDATE flow_compile_plans SET summary_json=jsonb_set(summary_json,'{delivery_version}',to_jsonb($1::int)) WHERE id='id'`, directDeliveryVersion)
	if _, ok := loadLatestCompilePlanJSON(t.Context(), db, "project", "flow"); ok {
		t.Fatal("accepted missing draft graph")
	}
	fixtureSQL(t, db, `INSERT INTO flow_graphs(id,bundle_id,version_id,updated_at) VALUES('g','flow','draft',now()-interval '1 hour')`)
	if _, ok := loadLatestCompilePlanJSON(t.Context(), db, "project", "flow"); !ok {
		t.Fatal("valid plan not returned")
	}
	fixtureSQL(t, db, `UPDATE flow_compile_plans SET summary_json=jsonb_set(summary_json,'{delivery_version}','22'::jsonb) WHERE id='id'`)
	if _, ok := loadLatestCompilePlanJSON(t.Context(), db, "project", "flow"); ok {
		t.Fatal("reused a plan whose injected fallback depends on outbound order")
	}
	fixtureSQL(t, db, `UPDATE flow_compile_plans SET summary_json=jsonb_set(summary_json,'{delivery_version}','23'::jsonb) WHERE id='id'`)
	if _, ok := loadLatestCompilePlanJSON(t.Context(), db, "project", "flow"); ok {
		t.Fatal("reused a plan with legacy Google suffixes in the AI group")
	}

	fixtureSQL(t, db, `UPDATE flow_compile_plans SET summary_json=jsonb_set(summary_json,'{delivery_version}',to_jsonb($1::int)) WHERE id='id'`, directDeliveryVersion)
	fixtureSQL(t, db, `UPDATE connection_bundles SET balancer_settings_json='{"strategy":{"type":"leastPing"}}' WHERE id='flow'`)
	if _, ok := loadLatestCompilePlanJSON(t.Context(), db, "project", "flow"); ok {
		t.Fatal("old strategy displayed after settings change")
	}
}

func TestPresetWriteRollsBackOnBalancerError(t *testing.T) {
	db := engineFixture(t, "connection_bundles")
	fixtureSQL(t, db, `INSERT INTO connection_bundles(id,project_id,name,balancer_settings_json) VALUES ('flow','project','Demo','{}');
 ALTER TABLE connection_bundles ADD CONSTRAINT fixture_reject_balancer CHECK(balancer_settings_json='{}'::jsonb)`)
	w := httptest.NewRecorder()
	flowstore.Serve(w, fixtureRequest("PUT", "x", `{"preset":{"action":"recommend"}}`), db, "project", "flow", true)
	if w.Code != 503 {
		t.Fatalf("expected failed recommendation, got %d", w.Code)
	}
	cfg, at, err := flowstore.Load(t.Context(), db, "flow")
	if err != nil || !at.IsZero() || cfg.Fingerprint != "" {
		t.Fatal("partial recommendation persisted", err)
	}
}

func TestClientAIIsSeparateFromServerDispatch(t *testing.T) {
	broad := []string{"domain:google.com", "domain:gstatic.com", "domain:googleapis.com", "domain:googleusercontent.com", "domain:ggpht.com"}
	server := sliceStrings(serverGoogleGeminiDomains(nil))
	client := sliceStrings(clientAIDomains(server))
	for _, d := range broad {
		if !slices.Contains(server, d) || slices.Contains(client, d) {
			t.Fatalf("Google routing leaked between server and client: %s", d)
		}
	}
	for _, d := range []string{"domain:gemini.google.com", "domain:gemini.gstatic.com", "domain:generativelanguage.googleapis.com", "full:appsgenaiserver-pa.clients.google.com"} {
		if !slices.Contains(client, d) {
			t.Fatalf("missing AI service %s", d)
		}
	}
	for _, d := range []string{"full:ai.google.dev", "full:proactivebackend-pa.googleapis.com"} {
		if slices.Contains(client, d) {
			t.Fatalf("matcher already covered: %s", d)
		}
	}
	manual := []string{"domain:google.example.org", "full:maps.googleapis.com", "full:example.com", "domain:sub.example.com"}
	if !slices.Equal(sliceStrings(clientAIDomains(manual)), manual) {
		t.Fatal("unrelated explicit rule expanded")
	}
}

func TestStockClientProbe(t *testing.T) {
	var saved bundleBalancerSettings
	if err := json.Unmarshal(flowconfig.RecommendedPreset().Balancer, &saved); err != nil {
		t.Fatal(err)
	}
	before := cloneMap(saved.PingConfig)
	topo := injectTopology{PrimaryExits: []injectExitTarget{{}, {}}}
	const stock = "https://www.gstatic.com/generate_204"
	const customURL = "https://probe.example.org/204?region=eu"
	for _, test := range []struct {
		strategy, destination, want string
	}{
		{"", "", stock},
		{"leastPing", stock, stock},
		{"leastPing", "https://connectivitycheck.gstatic.com/generate_204", stock},
		{"leastPing", customURL, customURL},
		{"random", customURL, customURL},
		{"roundRobin", "  ", stock},
	} {
		cfg := bundleBalancerSettings{PingConfig: cloneMap(before)}
		if test.strategy != "" {
			cfg.Strategy = map[string]any{"type": test.strategy}
		}
		cfg.PingConfig["destination"], cfg.PingConfig["interval"] = test.destination, "5s"
		input := cloneMap(cfg.PingConfig)
		doc := buildInjectTemplate("a110a110", ConfiguratorModeInjectHosts, topo, cfg, nil)
		obs := doc["observatory"].(map[string]any)
		if doc["burstObservatory"] != nil || obs["probeInterval"] != "60s" || obs["enableConcurrency"] != false ||
			obs["probeURL"] != test.want || !reflect.DeepEqual(input, cfg.PingConfig) {
			t.Fatalf("client probe for %q: %v", test.strategy, obs)
		}
	}
	saved.Strategy = map[string]any{"type": "leastLoad"}
	body := buildInjectTemplate("a110a110", ConfiguratorModeInjectHosts, topo, saved, nil)
	got := body["burstObservatory"].(map[string]any)["pingConfig"].(map[string]any)
	if body["observatory"] != nil || got["destination"] != stock || got["httpMethod"] != "GET" || got["interval"] != "15s" || got["timeout"] != "3s" || intVal(got["sampling"]) != 2 {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(before, saved.PingConfig) {
		t.Fatal("mutated server settings")
	}
	legacy := cloneMap(before)
	legacy["interval"], legacy["sampling"] = "45s", 4
	pc := clientPingConfig(legacy)
	if pc["destination"] != got["destination"] || pc["httpMethod"] != "GET" || pc["interval"] != "45s" || pc["sampling"] != 4 {
		t.Fatal("lost custom timing during probe upgrade", pc)
	}
	custom := cloneMap(before)
	custom["destination"] = "https://example.org/custom"
	if !reflect.DeepEqual(clientPingConfig(custom), custom) {
		t.Fatal("operator destination changed")
	}
	if c := buildInjectTemplate("a110a110", ConfiguratorModeInjectHosts, topo, bundleBalancerSettings{}, nil)["observatory"].(map[string]any); c["probeInterval"] != "60s" || c["probeURL"] != stock || c["enableConcurrency"] != false {
		t.Fatal(c)
	}
}

func TestClientGeminiLegacyFlow(t *testing.T) {
	input := []string{"domain:www.google.com", "domain:google.com", "domain:accounts.google.com", "domain:consent.google.com", "domain:waa-pa.clients6.google.com", "domain:ogs.google.com", "domain:www.gstatic.com", "domain:accounts.gstatic.com", "domain:elevenlabs.io"}
	want := append([]string{"domain:elevenlabs.io"}, geoassets.ClientGeminiDomains()...)
	before := slices.Clone(input)
	if got := clientAIDomains(input); !slices.Equal(got, want) || !slices.Equal(input, before) {
		t.Fatalf("generated AI group: %v", got)
	}
	custom := map[string]any{"ruleTag": "manual", "type": "field", "outboundTag": "direct", "domain": []any{"domain:accounts.google.com", "domain:waa-pa.clients6.google.com"}}
	topo := injectTopology{Relays: []injectRelayTarget{{}}, AIDomains: input}
	p := geoassets.Recommended()
	compiled := cloneMap(buildInjectTemplate(clientFlow, ConfiguratorModeInjectHosts, topo, bundleBalancerSettings{}, &p))
	live := cloneMap(buildInjectTemplate(clientFlow, ConfiguratorModeInjectHosts, topo, bundleBalancerSettings{}, &p, custom))
	for _, r := range sliceAny(live["routing"].(map[string]any)["rules"]) {
		rule := r.(map[string]any)
		if rule["ruleTag"] == "AXO-CLIENT-AI" {
			rule["domain"] = input
		}
	}
	updated, err := clientDocument(clientFlow, live, compiled, &p)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, r := range sliceAny(updated["routing"].(map[string]any)["rules"]) {
		rule := r.(map[string]any)
		switch rule["ruleTag"] {
		case "AXO-CLIENT-AI":
			if !slices.Equal(sliceStrings(rule["domain"]), want) {
				t.Fatal("wrong client selectors")
			}
			found++
		case "manual":
			if !reflect.DeepEqual(rule, custom) {
				t.Fatal("manual rule modified")
			}
			found++
		}
	}
	if found != 2 {
		t.Fatal("missing AI or manual rule")
	}
}
