package flowtools

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/looksmm/AxottleV2/internal/nativeengine"
	"github.com/looksmm/AxottleV2/internal/sitehealth"
)

func swedenFixture() dcCompileInput {
	f := simplePalette()
	n := f.Nodes["node-ru5"]
	n.Domain = "se.example.org"
	n.Name = "SE-1"
	f.Nodes[n.ID] = n
	f.Blocks[1].Data = map[string]any{
		"transport": "xhttp", "protocol": "vless", "security": "tls", "assigned_node_ids": []any{n.ID},
		"advanced": map[string]any{"port": 443}, "transport_settings": map[string]any{"mode": "auto", "path": "/sweden"},
		"protocol_template": "vless_xhttp_reality", "reality": map[string]any{"dest": "old.example.org:443"},
	}
	return f
}

func TestSwedenDirectTLS(t *testing.T) {
	f := swedenFixture()
	p := readPalette(t, f, "compiled")
	if len(p.Profiles) != 1 || p.Profiles[0].Role != "entry" || len(p.Profiles[0].OutboundNodeIDs) != 0 {
		t.Fatal("unexpected transit")
	}
	body := p.Profiles[0].Body
	in := cloneMap(sliceAny(body["inbounds"])[0])
	ss := cloneMap(in["streamSettings"])
	ts := cloneMap(ss["tlsSettings"])
	xs := cloneMap(ss["xhttpSettings"])
	if ss["security"] != "tls" || ss["network"] != "xhttp" || ss["realitySettings"] != nil || ts["serverName"] != "se.example.org" || ts["minVersion"] != "1.2" || ts["rejectUnknownSni"] != true || len(sliceAny(ts["certificates"])) != 1 {
		t.Fatal("missing TLS identity or certificates", ss)
	}
	crt := cloneMap(sliceAny(ts["certificates"])[0])
	if crt["certificateFile"] != "/etc/letsencrypt/live/se.example.org/fullchain.pem" || crt["keyFile"] != "/etc/letsencrypt/live/se.example.org/privkey.pem" || firstSliceString(ts["alpn"]) != "h2" || xs["host"] != "se.example.org" || xs["mode"] != "auto" || xs["path"] != "/sweden" {
		t.Fatal(ss)
	}
	rules := sliceAny(cloneMap(body["routing"])["rules"])
	if len(rules) != 1 || cloneMap(rules[0])["outboundTag"] != "DIRECT" {
		t.Fatal("direct rule missing", rules)
	}
	ensureEntryInboundCredentials(in, nil)
	merged, tag, e := mergeSharedEntryConfig(nil, body, "se.example.org", stringVal(in["tag"]), 443, "123")
	if e != nil || !strings.HasPrefix(tag, "entry-") || len(sliceAny(merged["inbounds"])) != 1 {
		t.Fatal(tag, e)
	}
}

func TestSiteHTTPSPortConflict(t *testing.T) {
	for _, tt := range []struct {
		protocol, transport, path string
		port                      int
		blocked                   bool
	}{
		{"vless", "xhttp", "/", 443, true}, {"vless", "xhttp", "/sweden", 443, true},
		{"vless", "ws", "/ws", 443, true}, {"vless", "raw", "", 443, true},
		{"vless", "xhttp", "/", 9443, false}, {"hysteria", "hysteria", "", 443, false},
	} {
		t.Run(fmt.Sprintf("%s-%d%s", tt.transport, tt.port, tt.path), func(t *testing.T) {
			f := swedenFixture()
			f.Sites = map[string]bool{"node-ru5": true}
			data := f.Blocks[1].Data
			delete(data, "protocol_template")
			data["protocol"], data["transport"] = tt.protocol, tt.transport
			data["advanced"] = map[string]any{"port": tt.port}
			data["transport_settings"] = map[string]any{"path": tt.path}
			doc, ok, err := buildDirectCompilePlan(f)
			if err != nil || !ok {
				t.Fatal(err)
			}
			found := false
			for _, issue := range doc["issues"].([]map[string]any) {
				if issue["code"] == "flow.site_https_conflict" {
					found = issue["severity"] == "error" && issue["field"] == "advanced.port" && strings.Contains(stringVal(issue["message"]), "se.example.org")
				}
			}
			if found != tt.blocked || (doc["status"] == "failed") != tt.blocked {
				t.Fatal(doc["status"], doc["issues"])
			}
		})
	}
}

func TestDirectXHTTPManagedTLS(t *testing.T) {
	const domain = "se.example.org"
	plan := readPalette(t, swedenFixture(), "compiled")
	body := plan.Profiles[0].Body
	want := cloneMap(sliceAny(body["inbounds"])[0])
	tag := stringVal(want["tag"])
	stream := func(in map[string]any) map[string]any { return in["streamSettings"].(map[string]any) }
	settings := func(in map[string]any) map[string]any { return stream(in)["tlsSettings"].(map[string]any) }
	if !validEntryTLS(want, domain) {
		t.Fatal("strict plan refused")
	}
	// A stored plan that predates the new policy must be recompiled. An
	// already applied listener of that exact shape may be migrated.
	legacy := cloneMap(body)
	before := sliceAny(legacy["inbounds"])[0].(map[string]any)
	stream(before)["tlsSettings"] = nodeHTTPServerTLS(domain, "h2")
	if validEntryTLS(before, domain) || checkSharedXHTTPTLS(before, want, domain) == nil {
		t.Fatal("accepted obsolete plan")
	}
	merged, active, err := mergeSharedEntryConfig(legacy, body, domain, tag, 443, "123")
	if err != nil || active != tag || len(sliceAny(merged["inbounds"])) != 1 {
		t.Fatal("failed upgrade", err)
	}
	got := cloneMap(sliceAny(merged["inbounds"])[0])
	if !validEntryTLS(got, domain) || settings(before)["minVersion"] != "1.2" || entryPath(got) != entryPath(want) {
		t.Fatal("unsafe merge or original mutated")
	}
	for key, bad := range map[string]any{
		"rejectUnknownSni": false, "minVersion": "1.1", "maxVersion": "1.2", "allowInsecure": true,
		"serverName": "other.example.org", "alpn": []any{"h2", "http/1.1"}, "cipherSuites": "legacy",
	} {
		in := cloneMap(want)
		settings(in)[key] = bad
		if validEntryTLS(in, domain) || checkSharedXHTTPTLS(want, in, domain) == nil {
			t.Error("accepted modified TLS", key)
		}
	}
	for key, bad := range map[string]any{"oneTimeLoading": true, "keyFile": "/tmp/key", "certificateFile": "/tmp/cert", "usage": "verify"} {
		in := cloneMap(before)
		sliceAny(settings(in)["certificates"])[0].(map[string]any)[key] = bad
		if checkSharedXHTTPTLS(want, in, domain) == nil {
			t.Error("adopted external certificate options", key)
		}
	}
}

func TestFirstDirectProtocols(t *testing.T) {
	for _, net := range []string{"xhttp", "raw", "grpc", "ws", "httpupgrade", "hysteria"} {
		t.Run(net, func(t *testing.T) {
			f := swedenFixture()
			data := f.Blocks[1].Data
			data["transport"] = net
			delete(data, "protocol_template")
			if net == "hysteria" {
				data["protocol"] = "hysteria"
			}
			n := f.Nodes["node-ru5"]
			p := readPalette(t, f, "compiled")
			in, _, e := pickEntryInbound(&p.Profiles[0], n.ID)
			if e != nil {
				t.Fatal(e)
			}
			x := firstEntry{Direct: directStarter(&p, n, in)}
			if !x.Direct.present() || !x.accepts(&p, n, in) {
				t.Fatalf("did not accept %s %v %v", net, in, p.Profiles[0].Body["routing"])
			}
			other := cloneMap(in)
			other["port"] = 9443
			if x.accepts(&p, n, other) {
				t.Fatal("changed port")
			}
			p.Profiles[0].NodeIDs = append(p.Profiles[0].NodeIDs, "other")
			if x.accepts(&p, n, in) {
				t.Fatal("multi-node replacement")
			}
		})
	}
}

func TestSwedenPlanBinding(t *testing.T) {
	db := swedenDB(t)
	_, _, remote, primary, _ := starterFixture()
	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("mutation during plan")
		}
		var res any
		switch r.URL.Path {
		case "/api/nodes/remote":
			res = remote
		case "/api/config-profiles/old":
			p := primary
			if mode == "manual" {
				p.Name = "manual"
			}
			res = p
		case "/api/hosts":
			res = []any{}
			if mode == "used" {
				res = []any{map[string]any{"inbound": map[string]string{"configProfileInboundUuid": "in"}}}
			}
		case "/api/internal-squads":
			res = map[string]any{"internalSquads": []any{}}
		default:
			t.Error(r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{"response": res})
	}))
	defer srv.Close()
	fixtureSQL(t, db, `INSERT INTO remnawave_connections(id,name,api_url,api_token_encrypted,project_id) VALUES('conn','local',$1,'fixture','project')`, srv.URL)
	f := swedenFixture()
	n := f.Nodes["node-ru5"]
	n.RemnawaveNodeID, n.IP = "remote", "192.0.2.1"
	f.Nodes[n.ID] = n
	s := LocalReality{Database: db}
	admin := func(_ *http.Request, path string, out any) int {
		if path != "/api/v1/auth/me" {
			t.Fatal(path)
		}
		if mode != "unauthorized" {
			if err := json.Unmarshal([]byte(`{"is_admin":true}`), out); err != nil {
				t.Fatal(err)
			}
		}
		return 200
	}
	var valid compiledPlanDoc
	for _, m := range []string{"starter", "manual", "unauthorized", "used", "expired", "foreign"} {
		mode = m
		if m == "expired" {
			fixtureSQL(t, db, `UPDATE node_domains SET cert_not_after=now()-interval '1 day'`)
		}
		if m == "foreign" {
			fixtureSQL(t, db, `UPDATE node_domains SET cert_not_after=now()+interval '1 day';DELETE FROM node_install_recipes`)
		}
		p := readPalette(t, f, "compiled")
		doc := map[string]any{"status": "compiled"}
		s.planBindings(fixtureRequest("POST", "connection-units/new/compile", "{}"), admin, "project", f.Nodes, doc, &p)
		issues, _ := doc["issues"].([]map[string]any)
		if len(issues) != 1 {
			t.Fatal(m, doc)
		}
		if m == "starter" {
			x := p.FirstEntries[n.ID]
			if doc["status"] != "compiled" || issues[0]["code"] != "flow.first_entry" || x.Site.Revision != "" || x.Hash == "" || x.Direct != (firstListener{Protocol: "vless", Network: "xhttp", Security: "tls", Port: 443}) || !strings.Contains(stringVal(issues[0]["message"]), "VLESS XHTTP + TLS") {
				t.Fatal(doc)
			}
			valid = p
		} else {
			want := "flow.first_entry_conflict"
			if m == "expired" {
				want = "flow.entry_certificate"
			}
			if m == "foreign" {
				want = "flow.profile_conflict"
			}
			if doc["status"] != "failed" || issues[0]["code"] != want || len(p.FirstEntries) > 0 {
				t.Fatal(m, doc)
			}
		}
		if m == "starter" || m == "used" || m == "foreign" {
			rw := &remnawaveClient{base: srv.URL, http: srv.Client(), first: valid.FirstEntries, journal: &profileJournal{db, "project", "conn", valid.BundleID, ""}}
			guard, err := rw.guardBinding(t.Context(), db, "project", "conn", n, remote, "entry")
			if m == "starter" && (err != nil || guard.starter == nil) || m != "starter" && err == nil {
				t.Fatal(m, err)
			}
		}
	}
}

func TestSwedenXHTTPRejectMismatch(t *testing.T) {
	for _, key := range []string{"domain", "port", "mode", "host", "sni", "path", "key", "listen"} {
		t.Run(key, func(t *testing.T) {
			f := swedenFixture()
			data := f.Blocks[1].Data
			switch key {
			case "domain":
				n := f.Nodes["node-ru5"]
				n.Domain = ""
				f.Nodes[n.ID] = n
			case "port":
				data["advanced"] = map[string]any{"port": 1234}
			case "listen":
				data["advanced"] = map[string]any{"listen": "127.0.0.1"}
			case "sni":
				data["tls"] = map[string]any{"serverName": "other.example.org"}
			case "key":
				data["tls"] = map[string]any{"keyFile": "/tmp/key"}
			default:
				data["transport_settings"] = map[string]any{key: "other.example.org"}
			}
			readPalette(t, f, "failed")
		})
	}
	f := swedenFixture()
	n := f.Nodes["node-ru5"]
	p := readPalette(t, f, "compiled")
	in, _, _ := pickEntryInbound(&p.Profiles[0], n.ID)
	for _, key := range []string{"path", "mode", "host", "certificates", "same"} {
		live := cloneMap(in)
		ss := live["streamSettings"].(map[string]any)
		switch key {
		case "same":
		case "certificates":
			delete(ss["tlsSettings"].(map[string]any), key)
		default:
			ss["xhttpSettings"].(map[string]any)[key] = map[string]string{"path": "/old", "host": "other.example.org", "mode": "packet-up"}[key]
		}
		if e := checkSharedXHTTPTLS(in, live, n.Domain); (e == nil) != (key == "same") {
			t.Fatal(key, e)
		}
	}
}

func swedenDB(t *testing.T) *sql.DB {
	t.Helper()
	db := engineFixture(t, "nodes agents agent_enrollment_tokens node_install_recipes node_domains decoy_site_deployments flow_generated_resources remnawave_connections core_flow_apply_operations connection_bundles connection_bundle_versions connection_bundle_nodes flow_graphs flow_blocks flow_edges flow_compile_plans health_unit_status node_ips agent_tasks node_config_contributions audit_log system_settings health_service_users")

	fixtureSQL(t, db, `ALTER TABLE core_flow_apply_operations ADD COLUMN IF NOT EXISTS confirmed_profiles jsonb NOT NULL DEFAULT '{}'::jsonb;
 INSERT INTO nodes(id,project_id,name,ip,domain,status,management_mode,remnawave_node_id,connection_id,node_port,config_profile_uuid)
 VALUES('node-ru5','project','SE-1','192.0.2.1','se.example.org','active','axottle_managed','remote','conn',3000,'old');
 INSERT INTO agents(id,node_id,auth_token_hash) VALUES('a','node-ru5','hash');
 INSERT INTO agent_enrollment_tokens(id,node_id,project_id,token_hash,token_prefix,used_by_agent,expires_at) VALUES('orig','node-ru5','project','hash','token','a',now());
 INSERT INTO node_domains(id,node_id,domain,cert_not_after) VALUES('domain','node-ru5','se.example.org',now()+interval '1 month');
 INSERT INTO node_install_recipes(id,node_id,mode,status,finished_at,params) VALUES
 ('orig','node-ru5','native_ssh','success',now(),'{"ip":"192.0.2.1","connection_id":"conn","node_port":3000,"remnawave_attach_mode":"create_new","deferred_registration":false,"active_inbounds":["in"],"config_profile_uuid":"old"}')`)

	return db
}

// Exercise the same handlers as Studio, including the saved plan, live
// preflight, profile handoff, client host and repeat submission.
func TestSwedenApply(t *testing.T) {
	t.Run("transfer", func(t *testing.T) { testSwedenApply(t, false) })
	t.Run("interrupted", func(t *testing.T) { testSwedenApply(t, true) })
}

func testSwedenApply(t *testing.T, interrupted bool) {
	db := swedenDB(t)
	_, _, remote, primary, _ := starterFixture()
	var saved remnaConfigProfile
	var bound, occupied, otherHost, otherNode atomic.Bool
	var writes, hosts atomic.Int32
	var listener, published atomic.Int32
	var public, drift, failSite atomic.Bool
	var catalog []remnaHostSummary
	var mu sync.Mutex
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var res any = map[string]any{}
		if r.Method != "GET" {
			writes.Add(1)
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/internal-squads":
			res = map[string]any{"internalSquads": []any{}}
		case "GET /api/hosts":
			list := append([]remnaHostSummary{}, catalog...)
			if otherHost.Load() {
				h := list[0]
				h.UUID, h.Remark = "manual", "manual"
				list = append(list, h)
			}
			res = list
		case "GET /api/nodes":
			n := remote
			n.ConfigProfile.ActiveConfigProfileUUID = saved.UUID
			list := []remnaNode{n}
			if otherNode.Load() {
				n.UUID = "second"
				list = append(list, n)
			}
			res = list
		case "GET /api/nodes/remote":
			n := remote
			if bound.Load() {
				n.ConfigProfile.ActiveConfigProfileUUID = saved.UUID
				n.ConfigProfile.ActiveInbounds = saved.Inbounds
			}
			res = n
		case "GET /api/config-profiles/old":
			res = primary
		case "GET /api/config-profiles/profile":
			res = saved
		case "GET /api/subscription-templates":
			res = map[string]any{"templates": []any{}}
		case "GET /api/config-profiles", "PATCH /api/subscription-templates":
		case "POST /api/subscription-templates":
			res = map[string]any{"uuid": "template"}
		case "POST /api/config-profiles", "PATCH /api/config-profiles":
			if err := json.NewDecoder(r.Body).Decode(&saved); err != nil {
				t.Error(err)
			}
			ins := sliceAny(saved.Config["inbounds"])
			if len(ins) != 1 {
				t.Error("wrong number of inbounds")
				w.WriteHeader(400)
				return
			}
			in := cloneMap(ins[0])
			if !validXHTTPTLS(in, "se.example.org") || intVal(in["port"]) != 443 && intVal(in["port"]) != 9443 {
				t.Error("invalid TLS")
			}
			listener.Store(int32(intVal(in["port"])))
			saved.UUID = "profile"
			saved.Inbounds = []remnaInboundRef{{"inbound", stringVal(in["tag"])}}
			res = saved
		case "PATCH /api/nodes":
			var body struct {
				ConfigProfile struct {
					ActiveConfigProfileUUID string
					ActiveInbounds          []string
				}
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.ConfigProfile.ActiveConfigProfileUUID != "profile" || fmt.Sprint(body.ConfigProfile.ActiveInbounds) != "[inbound]" {
				t.Error("wrong node patch")
			}
			bound.Store(true)
		case "POST /api/hosts", "PATCH /api/hosts":
			var h struct {
				Address, SNI, Host, Path, SecurityLayer, Alpn string
				VerifyPeerCertByName                          json.RawMessage
				Extra                                         map[string]any `json:"xhttpExtraParams"`
				Port                                          int
			}
			var summary remnaHostSummary
			var raw json.RawMessage
			if json.NewDecoder(r.Body).Decode(&raw) != nil || json.Unmarshal(raw, &summary) != nil || json.Unmarshal(raw, &h) != nil || h.Address != "se.example.org" || h.SNI != h.Address || h.Host != h.Address || string(h.VerifyPeerCertByName) != "null" || h.Alpn != "h2" || h.SecurityLayer != "DEFAULT" || h.Port != int(listener.Load()) || h.Path != "/sweden" || cloneMap(h.Extra["xmux"])["maxConnections"] != "3-5" || h.Extra["xPaddingBytes"] != "100-800" {
				t.Errorf("wrong host %+v", h)
			}
			published.Store(int32(h.Port))
			if _, ok := cloneMap(h.Extra["xmux"])["maxConcurrency"]; ok {
				t.Error("inactive maxConcurrency sent to Remnawave")
			}
			if r.Method == "POST" {
				summary.UUID = fmt.Sprintf("host%d", hosts.Add(1))
				catalog = append(catalog, summary)
			} else {
				for i, h := range catalog {
					if h.UUID == summary.UUID {
						catalog[i] = summary
					}
				}
			}
			res = map[string]string{"uuid": summary.UUID}
		default:
			t.Error("unexpected request", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"response": res})
	}))
	defer mock.Close()
	fixtureSQL(t, db, `INSERT INTO remnawave_connections(id,name,api_url,api_token_encrypted,project_id) VALUES('conn','local',$1,'fixture','project')`, mock.URL)
	fixtureSQL(t, db, `INSERT INTO connection_bundles(id,name,project_id,draft_version_id) VALUES('flow','Sweden','project','draft');
 INSERT INTO connection_bundle_versions(id,bundle_id,version_number,version_type,graph_snapshot_json) VALUES('draft','flow',1,'fixture','{}');
 INSERT INTO flow_graphs(id,bundle_id,version_id) VALUES('graph','flow','draft')`)
	api := nativeengine.NewAPIPlane(db, nil)
	s := LocalReality{Database: db}
	s.checkSite = func(_ context.Context, target sitehealth.Target) error {
		if !public.Load() || listener.Load() != 9443 || target.Host != "se.example.org" {
			t.Fatal("premature site check")
		}
		if failSite.Load() {
			return fmt.Errorf("HTTP 400")
		}
		return nil
	}
	s.PostTask = func(_ *http.Request, _ string, body, out any) int {
		kind := body.(map[string]any)["kind"].(string)
		raw := []byte(`{}`)
		switch kind {
		case "listener.inspect":
			var targets []any
			for _, port := range []int{443, 9443} {
				owners := []any{}
				if bound.Load() && port == int(listener.Load()) {
					owners = append(owners, map[string]any{"process": "xray"})
				}
				if occupied.Load() || public.Load() && port == 443 {
					owners = append(owners, map[string]any{"process": "other"})
				}
				targets = append(targets, map[string]any{"port": port, "protocol": "tcp", "supported": true, "free": len(owners) == 0, "owners": owners})
			}
			raw, _ = json.Marshal(map[string]any{"targets": targets})
		case "webserver.config":
			payload := body.(map[string]any)["payload"].(map[string]any)
			switch payload["action"] {
			case "flow_restore":
				if listener.Load() == 443 || public.Swap(true) {
					t.Fatal("unsafe Nginx change")
				}
			case "flow_release":
				if !public.Swap(false) {
					t.Fatal("unexpected rollback")
				}
			case "flow_check":
			default:
				t.Fatal(payload["action"])
			}
			mode, revision := "local", "a"
			if public.Load() {
				mode, revision = "staged", "b"
			}
			if drift.Load() {
				revision = "c"
			}
			raw, _ = json.Marshal(map[string]any{"path": payload["path"], "revision": strings.Repeat(revision, 64), "flow_mode": mode, "valid": true, "applied": true})
		case "ufw.management.apply", "ufw.apply_rule":
			if !bound.Load() {
				t.Fatal("premature firewall change")
			}
		default:
			t.Fatalf("unexpected task %s", kind)
		}
		*out.(*firewallTask) = firewallTask{ID: "tk_test", Node: "node-ru5", Kind: kind, Status: "succeeded", Result: raw}
		return http.StatusOK
	}
	read := func(r *http.Request, path string, out any) int {
		if path == "/api/v1/auth/me" {
			if err := json.Unmarshal([]byte(`{"is_admin":true}`), out); err != nil {
				t.Fatal(err)
			}
			return 200
		}
		code, _ := api.TryReadJSON(r, path, out)
		return code
	}
	api.Commands = NativeCommands{Service: &s, Read: read}
	const root = "connection-units/flow/"
	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		req := fixtureRequest(method, root+path, body)
		if method == "PUT" && path == "graph" {
			prev := httptest.NewRecorder()
			if !api.Handle(prev, fixtureRequest("GET", root+path, "")) || prev.Code != 200 {
				t.Fatal("read graph", prev.Code, prev.Body)
			}
			req.Header.Set("X-Axottle-Graph-Stamp", prev.Header().Get("X-Axottle-Graph-Stamp"))
		}
		if path == "apply" {
			s.SharedTransitApply(w, req, read, http.NotFoundHandler())
		} else if !api.Handle(w, req) || w.Code != 200 {
			t.Fatal(path, w.Code, w.Body)
		}
		return w
	}
	const graph = `{"blocks":[{"id":"gw","type":"gateway_root","data":{}},{"id":"entry","type":"entry_node","data":{"protocol":"vless","security":"tls","transport":"xhttp","transport_settings":{"mode":"auto","path":"/sweden","extra":{"xPaddingBytes":"100-800","xmux":{"maxConnections":"3-5","maxConcurrency":0,"hKeepAlivePeriod":60}}},"assigned_node_ids":["node-ru5"],"advanced":{"port":443}}},{"id":"out","type":"internet","data":{}}],"edges":[{"id":"a","source_block_id":"gw","target_block_id":"entry"},{"id":"b","source_block_id":"entry","target_block_id":"out"}]}`
	call("PUT", "graph", graph)
	call("PUT", "configurator", `{"mode":"inject_hosts"}`)
	w := call("POST", "compile", "{}")
	var plan struct{ ID, Revision, Status string }
	if json.Unmarshal(w.Body.Bytes(), &plan) != nil || plan.Status != "compiled" || !strings.Contains(w.Body.String(), "flow.first_entry") {
		t.Fatal("plan", w.Body)
	}
	payload, _ := json.Marshal(map[string]string{"expected_compile_plan_id": plan.ID, "expected_compile_revision": plan.Revision})
	// A site can be installed after the plan was reviewed. A stale plan must
	// never reach the Nginx handoff or create a Remnawave profile.
	fixtureSQL(t, db, `INSERT INTO decoy_site_deployments(id,template_id,node_id,domain,deploy_status,metadata_json)
 VALUES('site','inkdown','node-ru5','SE.EXAMPLE.ORG','deployed','{"active_version":"v1"}')`)
	w = call("POST", "apply", string(payload))
	if w.Code != 409 || writes.Load() != 0 || !strings.Contains(w.Body.String(), "flow.site_https_conflict") {
		t.Fatal("late site conflict", w.Code, w.Body, writes.Load())
	}
	fixtureSQL(t, db, `UPDATE decoy_site_deployments SET enabled=false WHERE id='site'`)
	occupied.Store(true)
	w = call("POST", "apply", string(payload))
	if w.Code < 400 || writes.Load() != 0 || !strings.Contains(w.Body.String(), "TCP/443") {
		t.Fatal("busy port", w.Code, w.Body)
	}
	occupied.Store(false)
	w = call("POST", "apply", string(payload))
	if w.Code != 200 || !bound.Load() || hosts.Load() != 2 {
		t.Fatal("apply", w.Code, w.Body, hosts.Load())
	}
	before := writes.Load()
	w = call("POST", "apply", string(payload))
	if w.Code != 200 || before != writes.Load() {
		t.Fatal("retry", w.Code, w.Body)
	}
	// A mode change on the same Flow is not a second listener. Simulate
	// a manual host and a shared profile before allowing the actual update.
	call("PUT", "graph", strings.Replace(graph, `"mode":"auto"`, `"mode":"packet-up"`, 1))
	compile := func(ok bool) {
		t.Helper()
		w = call("POST", "compile", "{}")
		if json.Unmarshal(w.Body.Bytes(), &plan) != nil || (plan.Status == "compiled") != ok || !ok && !strings.Contains(w.Body.String(), "flow.entry_port_conflict") || before != writes.Load() {
			t.Fatal("mode plan", w.Code, w.Body)
		}
	}
	for _, other := range []*atomic.Bool{&otherHost, &otherNode} {
		other.Store(true)
		compile(false)
		other.Store(false)
	}
	compile(true)
	payload, _ = json.Marshal(map[string]string{"expected_compile_plan_id": plan.ID, "expected_compile_revision": plan.Revision})
	otherHost.Store(true)
	w = call("POST", "apply", string(payload))
	if w.Code != 409 || !strings.Contains(w.Body.String(), "flow.entry_port_conflict") || before != writes.Load() {
		t.Fatal("late consumer", w.Code, w.Body)
	}
	otherHost.Store(false)
	compile(true)
	payload, _ = json.Marshal(map[string]string{"expected_compile_plan_id": plan.ID, "expected_compile_revision": plan.Revision})
	w = call("POST", "apply", string(payload))
	mu.Lock()
	if w.Code != 200 || hosts.Load() != 2 || len(sliceAny(saved.Config["inbounds"])) != 1 || xhttpMode(cloneMap(sliceAny(saved.Config["inbounds"])[0])) != "packet-up" {
		t.Fatal("retune", w.Code, w.Body, hosts.Load())
	}
	tag := saved.Inbounds[0].Tag
	mu.Unlock()

	// Legacy site was handed off before the HTTPS conflict guard existed.
	fixtureSQL(t, db, "UPDATE decoy_site_deployments SET enabled=true WHERE id='site'")
	next := strings.Replace(graph, `"mode":"auto"`, `"mode":"packet-up"`, 1)
	call("PUT", "graph", strings.Replace(next, `"port":443`, `"port":9443`, 1))
	before = writes.Load()
	otherHost.Store(true)
	compile(false)
	otherHost.Store(false)
	compile(true)
	if !strings.Contains(w.Body.String(), "flow.site_return") {
		t.Fatal("missing review", w.Body)
	}
	payload, _ = json.Marshal(map[string]string{"expected_compile_plan_id": plan.ID, "expected_compile_revision": plan.Revision})
	drift.Store(true)
	w = call("POST", "apply", string(payload))
	if w.Code < 400 || writes.Load() != before {
		t.Fatal("site changed", w.Code, w.Body)
	}
	drift.Store(false)
	failSite.Store(true)
	w = call("POST", "apply", string(payload))
	if w.Code < 400 || !strings.Contains(w.Body.String(), "HTTP 400") || public.Load() || listener.Load() != 443 || published.Load() != 443 {
		t.Fatal("rollback", w.Code, w.Body, public.Load(), listener.Load(), published.Load())
	}
	failSite.Store(false)
	if interrupted {
		// The panel stopped after the listener PATCH. The original host and
		// the local Nginx remain unchanged until the reviewed plan resumes.
		mu.Lock()
		sliceAny(saved.Config["inbounds"])[0].(map[string]any)["port"] = 9443
		listener.Store(9443)
		mu.Unlock()
	}
	w = call("POST", "apply", string(payload))
	mu.Lock()
	defer mu.Unlock()
	if w.Code != 200 || !public.Load() || listener.Load() != 9443 || published.Load() != 9443 || hosts.Load() != 2 || len(saved.Inbounds) != 1 || saved.Inbounds[0].Tag != tag {
		t.Fatal("move", w.Code, w.Body, public.Load(), listener.Load(), published.Load())
	}
}

func TestEntryTLSModesAndExtra(t *testing.T) {
	for _, mode := range []string{"1.2", "1.3", "1.1", ""} {
		f := swedenFixture()
		d := f.Blocks[1].Data
		d["tls"] = map[string]any{"minVersion": mode}
		d["transport_settings"].(map[string]any)["extra"] = map[string]any{"xmux": map[string]any{"maxConnections": 3}}
		if mode == "1.1" || mode == "" {
			readPalette(t, f, "failed")
			continue
		}
		plan := readPalette(t, f, "compiled")
		p := plan.Profiles[0]
		in := cloneMap(sliceAny(p.Body["inbounds"])[0])
		ss := cloneMap(in["streamSettings"])
		if cloneMap(ss["tlsSettings"])["minVersion"] != mode || !validEntryTLS(in, "se.example.org") {
			t.Fatal(mode)
		}
		if cloneMap(ss["xhttpSettings"])["extra"] != nil || p.ClientXHTTP[stringVal(in["tag"])].Connections != "3" {
			t.Fatal("client options misplaced")
		}
	}
	f := swedenFixture()
	f.Blocks[1].Data["transport_settings"].(map[string]any)["extra"] = map[string]any{"xmux": map[string]any{"maxConnections": 1, "maxConcurrency": 2}}
	readPalette(t, f, "failed")
}
