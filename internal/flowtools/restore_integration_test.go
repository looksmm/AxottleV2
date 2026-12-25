package flowtools

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2-sdk/tcprelay"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

// TEST_ENGINE_DATABASE_URL supplies the Engine v2.0.5 schema. Copy only table
// definitions into a private schema. Fixtures and requests never use public data.
func engineFixture(t *testing.T, tables string) *sql.DB {
	t.Helper()
	dsn := os.Getenv("TEST_ENGINE_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires migrated Engine schema")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin := stdlib.OpenDB(*cfg)
	schema := fmt.Sprintf("flow_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, err := admin.Exec("DROP SCHEMA " + schema + " CASCADE")
		admin.Close()
		if err != nil {
			t.Error(err)
		}
	})
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { db.Close() })
	for _, table := range strings.Fields("admins admin_projects admin_totp sessions projects " + tables) {
		if _, err := db.Exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)"); err != nil {
			t.Fatal(err)
		}
	}
	fixtureSQL(t, db, `INSERT INTO admins(id,username,permissions,global_projects) VALUES('operator','fixture','["global.admin"]',true);
 INSERT INTO projects(id,name) VALUES('project','Fixture')`)
	fixtureSQL(t, db, `INSERT INTO sessions(id,admin_id,token_hash,expires_at) VALUES('session','operator',$1,now()+interval '1 hour')`, fmt.Sprintf("%x", sha256.Sum256([]byte("fixture-session"))))
	return db
}
func fixtureSQL(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}
func fixtureRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, "http://panel.test/api/v1/"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer fixture-session")
	req.Header.Set("X-Axottle-Project", "project")
	req.Header.Set("Origin", "http://panel.test")
	return req
}

func TestRestoreCompileAndApply(t *testing.T) {
	db := engineFixture(t, "connection_bundles connection_bundle_versions connection_bundle_nodes flow_graphs flow_blocks flow_edges flow_compile_plans core_flow_apply_operations health_unit_status nodes node_ips agents agent_tasks node_config_contributions flow_generated_resources audit_log remnawave_connections system_settings")
	fixtureSQL(t, db, `ALTER TABLE core_flow_apply_operations ADD COLUMN IF NOT EXISTS confirmed_profiles jsonb NOT NULL DEFAULT '{}'::jsonb`)
	api := nativeengine.NewAPIPlane(db, nil)
	service := LocalReality{Database: db}
	var observedPort atomic.Int32
	var expectRelay atomic.Bool
	var hostPositionNow atomic.Int32
	var lastHost atomic.Pointer[remnaHostSummary]
	var mutations atomic.Int32
	var manual atomic.Bool
	var assigned atomic.Pointer[remnaConfigProfile]
	var saved remnaConfigProfile
	var disconnect atomic.Pointer[context.CancelFunc]
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			mutations.Add(1)
		}
		var result any = map[string]any{}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/internal-squads":
			result = map[string]any{"internalSquads": []map[string]string{{"uuid": "selected"}, {"uuid": "other"}}}
		case "GET /api/internal-squads/selected":
			result = map[string]any{"uuid": "selected", "inbounds": []map[string]string{{"uuid": "inbound"}}}
		case "GET /api/nodes/remote":
			n := remnaNode{UUID: "remote"}
			n.ConfigProfile.ActiveInbounds = []remnaInboundRef{}
			if prior := assigned.Load(); prior != nil {
				n.ConfigProfile.ActiveConfigProfileUUID = prior.UUID
				n.ConfigProfile.ActiveInbounds = prior.Inbounds
			}
			if manual.Load() {
				n.ConfigProfile.ActiveConfigProfileUUID = "legacy"
				n.ConfigProfile.ActiveInbounds = []remnaInboundRef{{"in", "legacy"}}
			}
			result = n
		case "PATCH /api/nodes":
			copy := saved
			assigned.Store(&copy)
		case "GET /api/config-profiles/profile":
			result = saved
		case "GET /api/subscription-templates":
			result = map[string]any{"templates": []any{}}
		case "GET /api/config-profiles", "PATCH /api/subscription-templates":
		case "POST /api/subscription-templates":
			result = map[string]any{"uuid": "template"}
		case "POST /api/config-profiles", "PATCH /api/config-profiles":
			var input struct {
				Config map[string]any
			}
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(sliceAny(input.Config["inbounds"])) < 1 {
				t.Errorf("profile %v", err)
				w.WriteHeader(400)
				return
			}
			saved = remnaConfigProfile{UUID: "profile", Name: "axottle-entry-test", Config: input.Config}
			for i, item := range sliceAny(input.Config["inbounds"]) {
				id := "inbound"
				if i > 0 {
					id += fmt.Sprint(i)
				}
				saved.Inbounds = append(saved.Inbounds, remnaInboundRef{id, stringVal(cloneMap(item)["tag"])})
			}
			result = saved
		case "GET /api/hosts":
			result = []any{}
			if pos := hostPositionNow.Load(); pos != 0 {
				h := *lastHost.Load()
				position := int(pos)
				h.ViewPosition = &position
				result = []any{h, map[string]any{"uuid": "other", "viewPosition": 2}}
			}
		case "POST /api/hosts/actions/reorder":
			var body struct{ Hosts []hostPosition }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Hosts) != 1 || body.Hosts[0] != (hostPosition{"host", 1}) {
				t.Error("must restore just the manually ordered host")
				w.WriteHeader(400)
				return
			}
			hostPositionNow.Store(1)
			result = map[string]bool{"isUpdated": true}
		case "POST /api/hosts", "PATCH /api/hosts":
			var host struct {
				remnaHostSummary
				Fingerprint    string
				InternalSquads json.RawMessage
				ViewPosition   json.RawMessage
			}
			if err := json.NewDecoder(r.Body).Decode(&host); err != nil {
				t.Error(err)
			}
			if expectRelay.Load() && (host.Address != "relay.example" || host.SNI != "entry.example" || host.Port != 8443) {
				t.Errorf("wrong relay delivery %q %q %d", host.Address, host.SNI, host.Port)
			}
			if host.Fingerprint != "edge" {
				t.Errorf("wrong published fingerprint %q", host.Fingerprint)
			}
			if host.ViewPosition != nil {
				t.Error("order is not a host write property")
			}
			if r.Method == "POST" {
				if host.InternalSquads != nil {
					t.Error("unexpected filter for unassigned Flow")
				}
				if !hostPositionNow.CompareAndSwap(0, 1) {
					t.Error("existing host was recreated")
				}
			} else {
				var squads struct {
					Mode   string
					Squads []string
				}
				if err := json.Unmarshal(host.InternalSquads, &squads); err != nil || squads.Mode != "ALLOW_ONLY" || len(squads.Squads) != 1 || squads.Squads[0] != "selected" {
					t.Error("host update must only allow the selected squad")
				}
				// Simulate Remnawave moving an existing host to the end on save.
				hostPositionNow.Store(298)
			}
			host.UUID = "host"
			lastHost.Store(&host.remnaHostSummary)
			observedPort.Store(int32(host.Port))
			// Remnawave has the host but the original browser request ends
			// just before Core commits the Flow version.
			if cancel := disconnect.Swap(nil); cancel != nil {
				(*cancel)()
			}
			result = map[string]string{"uuid": "host"}
		default:
			t.Errorf("unexpected Remnawave request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"response": result})
	}))
	defer mock.Close()
	fixtureSQL(t, db, `INSERT INTO remnawave_connections(id,name,api_url,api_token_encrypted,project_id) VALUES('conn','local',$1,'fixture','project')`, mock.URL)
	fixtureSQL(t, db, `INSERT INTO nodes(id,project_id,name,ip,domain,remnawave_node_id) VALUES('node','project','Entry','192.0.2.1','entry.example','remote');
 UPDATE nodes SET connection_id='conn',management_mode='axottle_managed',status='active' WHERE id='node';
 INSERT INTO connection_bundles(id,name,project_id,draft_version_id,active_version_id) VALUES('flow','Fixture','project','draft','active');
 INSERT INTO flow_graphs(id,bundle_id,version_id) VALUES('graph','flow','draft');
 INSERT INTO flow_compile_plans(id,bundle_id,version_id,summary_json) VALUES('obsolete','flow','draft','{"id":"obsolete"}')`)
	for i, id := range []string{"older", "active", "draft"} {
		port := []int{9443, 8443, 443}[i]
		snapshot := fmt.Sprintf(`{"layout":{"x":%d},"blocks":[{"id":"entry","type":"entry_node","position_x":%d,"data":{"assigned_node_ids":["node"],"advanced":{"port":%d},"reality":{"dest":"entry.example:443","serverNames":["entry.example"]}}},{"id":"out","type":"internet","data":{}}],"edges":[{"id":"edge","source_block_id":"entry","target_block_id":"out"}]}`, port, port, port)
		fixtureSQL(t, db, `INSERT INTO connection_bundle_versions(id,bundle_id,version_number,version_type,graph_snapshot_json) VALUES($1,'flow',$2,'fixture',$3::jsonb)`, id, i+1, snapshot)
	}
	// Existing installations have the mode-only schema. Both URLs must
	// preserve that mode when the fingerprint is edited independently.
	fixtureSQL(t, db, `CREATE TABLE axottle_flow_configurator(bundle_id text PRIMARY KEY,mode text NOT NULL,updated_at timestamptz NOT NULL DEFAULT now());
	INSERT INTO axottle_flow_configurator(bundle_id,mode) VALUES('flow','server_balancer')`)
	config := func(url, method, body string, want int) flowconfig.Settings {
		t.Helper()
		w := httptest.NewRecorder()
		if !api.Handle(w, fixtureRequest(method, url, body)) || w.Code != want {
			t.Fatalf("%s %s: %d %s", method, url, w.Code, w.Body)
		}
		var result flowconfig.Settings
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	const native = "connection-units/flow/configurator"
	const alias = "flow-tools/configurator/flow"
	if got := config(native, "GET", "", 200); got.Mode != ConfiguratorModeServerBalancer || got.Fingerprint != "" {
		t.Fatal(got)
	}
	config(native, "PUT", `{"fingerprint":"unknown"}`, 400)
	if got := config(alias, "PUT", `{"fingerprint":"Safari"}`, 200); got.Fingerprint != "safari" || got.Mode != ConfiguratorModeServerBalancer {
		t.Fatal(got)
	}
	if got := config(native, "PUT", `{"mode":"server_balancer"}`, 200); got.Fingerprint != "safari" {
		t.Fatal(got)
	}
	if got := config(alias, "GET", "", 200); got.Fingerprint != "safari" {
		t.Fatal(got)
	}
	config(native, "PUT", `{"fingerprint":""}`, 200)
	config(native, "PUT", `{"xhttp":{"managed":true,"maxConcurrency":"20","maxConnections":"2-6"}}`, 400)
	config(native, "PUT", `{"xhttp":{"managed":true,"mode":"stream-one","maxConnections":"2-6","hKeepAlivePeriod":600}}`, 200)
	config(native, "PUT", `{"preset":{"action":"create","name":"transport"}}`, 200)
	config(native, "PUT", `{"xhttp":{"managed":true}}`, 200)
	config(native, "PUT", `{"preset":{"action":"apply","name":"transport"}}`, 200)
	var conn string
	if err := db.QueryRow("select xhttp->>'maxConnections' from axottle_flow_configurator where bundle_id='flow'").Scan(&conn); err != nil || conn != "2-6" {
		t.Fatal("missing transport preset", err)
	}
	config(native, "PUT", `{"xhttp":{}}`, 200)
	read := func(r *http.Request, path string, out any) int { code, _ := api.TryReadJSON(r, path, out); return code }
	api.Commands = NativeCommands{Service: &service, Read: read}
	countPlans := func() int {
		t.Helper()
		var n int
		if err := db.QueryRow("SELECT count(*) FROM flow_compile_plans").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, tc := range []struct {
		path, body string
		port       int
	}{{"discard-draft", "{}", 8443}, {"rollback", `{"version_id":"older"}`, 9443}} {
		root := "connection-units/flow/"
		if tc.path == "rollback" {
			fixtureSQL(t, db, "UPDATE connection_bundles SET internal_squad_id='selected' WHERE id='flow'")
		}
		w := httptest.NewRecorder()
		if !api.Handle(w, fixtureRequest("POST", root+tc.path, tc.body)) || w.Code != 200 {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
		var x, layout int
		if err := db.QueryRow(`SELECT b.position_x,(g.layout_json->>'x')::int FROM flow_blocks b JOIN flow_graphs g ON b.graph_id=g.id WHERE b.id='entry'`).Scan(&x, &layout); err != nil || x != tc.port || layout != tc.port {
			t.Fatalf("restored graph %d/%d: %v", x, layout, err)
		}
		w = httptest.NewRecorder()
		beforePlans := countPlans()
		if !api.Handle(w, fixtureRequest("GET", root+"compile-plan", "")) || w.Code != 200 || !strings.Contains(w.Body.String(), "requires_compile") || countPlans() != beforePlans {
			t.Fatal("reading a missing plan changed draft", w.Code, w.Body)
		}
		w = httptest.NewRecorder()
		if !api.Handle(w, fixtureRequest("POST", root+"compile", "{}")) || w.Code != 200 || countPlans() != beforePlans+1 {
			t.Fatal("compile-plan", w.Code, w.Body.String())
		}
		var plan struct {
			ID, Revision, Status string
			Entries              []entryEndpoint `json:"entry_endpoints"`
			Applied              []entryEndpoint `json:"applied_entries"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &plan); err != nil || plan.ID == "obsolete" || plan.Status != "compiled" {
			t.Fatal("plan", w.Body.String())
		}
		if len(plan.Entries) != 1 || plan.Entries[0].ClientPort != tc.port || plan.Entries[0].XrayPort != tc.port || plan.Entries[0].Target != "entry.example:443" {
			t.Fatalf("entry plan disagrees with draft port %d: %+v", tc.port, plan.Entries)
		}
		if tc.path == "rollback" && (len(plan.Applied) != 1 || plan.Applied[0].ClientPort != 8443 || plan.Applied[0].XrayPort != 8443) {
			t.Fatalf("previous publication missing: %+v", plan.Applied)
		}
		payload, _ := json.Marshal(map[string]string{"expected_compile_plan_id": plan.ID, "expected_compile_revision": plan.Revision})
		if tc.path == "discard-draft" {
			before := mutations.Load()
			config(native, "PUT", `{"fingerprint":"edge"}`, 200)
			w = httptest.NewRecorder()
			service.SharedTransitApply(w, fixtureRequest("POST", root+"apply", string(payload)), read, http.NotFoundHandler())
			if w.Code != 409 || mutations.Load() != before {
				t.Fatalf("stale plan applied: %d %s", w.Code, w.Body)
			}
			oldRevision := plan.Revision
			w = httptest.NewRecorder()
			if !api.Handle(w, fixtureRequest("POST", root+"compile", "{}")) || w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &plan) != nil || plan.Revision == oldRevision {
				t.Fatal("cached plan retained after fingerprint change")
			}
			payload, _ = json.Marshal(map[string]string{"expected_compile_plan_id": plan.ID, "expected_compile_revision": plan.Revision})
		}
		manual.Store(true)
		beforeConflict := mutations.Load()
		w = httptest.NewRecorder()
		service.SharedTransitApply(w, fixtureRequest("POST", root+"apply", string(payload)), read, http.NotFoundHandler())
		if w.Code != 409 || !strings.Contains(w.Body.String(), "flow.profile_conflict") || mutations.Load() != beforeConflict {
			t.Fatal("unprotected manual profile", w.Code, w.Body.String())
		}
		manual.Store(false)
		service.PostTask = func(_ *http.Request, _ string, body, resp any) int {
			if cloneMap(body)["kind"] != "listener.inspect" {
				t.Fatal("unexpected task before port conflict")
			}
			*resp.(*firewallTask) = firewallTask{ID: "inspect", Node: "node", Kind: "listener.inspect", Status: "succeeded", Result: json.RawMessage(fmt.Sprintf(`{"targets":[{"port":%d,"protocol":"tcp","free":false},{"port":2053,"protocol":"tcp","free":true}]}`, tc.port))}
			return 200
		}
		w = httptest.NewRecorder()
		service.SharedTransitApply(w, fixtureRequest("POST", root+"apply", string(payload)), read, http.NotFoundHandler())
		service.PostTask = nil
		if w.Code != 409 || !strings.Contains(w.Body.String(), "flow.entry_port_conflict") || mutations.Load() != beforeConflict {
			t.Fatal("conflicting port must not change remote state", w.Code, w.Body.String())
		}
		var pending int
		if err := db.QueryRow("SELECT count(*) FROM core_flow_apply_operations WHERE flow_id='flow' AND status='reconciliation_required'").Scan(&pending); err != nil || pending != 0 {
			t.Fatal("conflict recorded a write intent", pending, err)
		}
		for _, failure := range []struct{ table, column, message string }{
			{"axottle_flow_configurator", "mode", "read flow configurator"},
			{"node_config_contributions", "body_fragment_json", "load active transit inbounds"},
		} {
			before := mutations.Load()
			fixtureSQL(t, db, "ALTER TABLE "+failure.table+" RENAME COLUMN "+failure.column+" TO unavailable")
			w = httptest.NewRecorder()
			service.SharedTransitApply(w, fixtureRequest("POST", root+"apply", string(payload)), read, http.NotFoundHandler())
			if w.Code < 400 || !strings.Contains(w.Body.String(), failure.message) || mutations.Load() != before {
				t.Fatalf("apply with unavailable %s: %d %s, remote mutations %d", failure.table, w.Code, w.Body.String(), mutations.Load()-before)
			}
			fixtureSQL(t, db, "ALTER TABLE "+failure.table+" RENAME COLUMN unavailable TO "+failure.column)
		}
		w = httptest.NewRecorder()
		req := fixtureRequest("POST", root+"apply", string(payload))
		ctx, cancel := context.WithCancel(req.Context())
		disconnect.Store(&cancel)
		service.SharedTransitApply(w, req.WithContext(ctx), read, http.NotFoundHandler())
		disconnected := ctx.Err() != nil
		cancel()
		if !disconnected || w.Code != 200 || int(observedPort.Load()) != tc.port || hostPositionNow.Load() != 1 {
			t.Fatalf("apply after %s: %d port=%d %s", tc.path, w.Code, observedPort.Load(), w.Body.String())
		}
		// The client saw a disconnect. Retrying the same plan must recover
		// its receipt without publishing or disabling hosts again.
		beforeRetry := mutations.Load()
		w = httptest.NewRecorder()
		service.SharedTransitApply(w, fixtureRequest("POST", root+"apply", string(payload)), read, http.NotFoundHandler())
		if w.Code != 200 || w.Header().Get("X-Axottle-Apply-Receipt") != "verified" || mutations.Load() != beforeRetry {
			t.Fatalf("retry was not idempotent: %d %s", w.Code, w.Body)
		}
		var committed int
		if err := db.QueryRow(`SELECT (v.graph_snapshot_json->'blocks'->0->'data'->'advanced'->>'port')::int FROM connection_bundle_versions v JOIN connection_bundles b ON b.active_version_id=v.id WHERE b.id='flow'`).Scan(&committed); err != nil || committed != tc.port {
			t.Fatalf("committed port %d: %v", committed, err)
		}
	}
	// The graph alone must drive the Remnawave host. Only the external TLS
	// probe and the remote API are simulated. No separate settings write.
	// Start from one consistent, active XHTTP listener on the target.
	active := assigned.Load()
	if active == nil || len(active.Inbounds) == 0 {
		t.Fatal("no applied entry")
	}
	route := active.Inbounds[0]
	inbound, _ := buildEntryInbound(route.Tag, map[string]any{"security": "reality", "transport": "xhttp", "advanced": map[string]any{"port": 443}, "reality": map[string]any{"dest": "entry.example:443", "serverNames": []any{"entry.example"}}}, nodeMeta{ID: "node", Name: "Entry", IP: "5.6.7.8", Domain: "entry.example"}, "edge")
	ensureEntryInboundCredentials(inbound, nil)
	saved = remnaConfigProfile{UUID: active.UUID, Name: active.Name, Inbounds: []remnaInboundRef{route}, Config: map[string]any{"inbounds": []any{inbound}}}
	initial := saved
	assigned.Store(&initial)
	fixtureSQL(t, db, tcprelaystore.Schema)
	fixtureSQL(t, db, `
 UPDATE nodes SET ip='5.6.7.8' WHERE id='node';
 INSERT INTO nodes(id,project_id,ip,name,domain,management_mode,status,connection_id,node_type,runtime_mode,node_port) VALUES('relay','project','1.1.1.1','WL','Relay.Example.','axottle_managed','active','conn','relay','systemd_relay',8443);
 INSERT INTO agents(id,node_id,auth_token_hash,status,last_heartbeat_at) VALUES('a','node','h1','online',now()),('b','relay','h2','online',now());
 INSERT INTO core_tcp_relays VALUES('relay','node','1.1.1.1',8443,'5.6.7.8','entry.example',256,'verified',now(),'nginx');
 UPDATE node_config_contributions SET body_fragment_json='{"inbounds":[{"port":443,"protocol":"vless","streamSettings":{"network":"xhttp","security":"reality","realitySettings":{"serverNames":["entry.example"]}}}]}' WHERE profile_role='entry' AND status='active' AND node_id='node'`)
	const base = "connection-units/flow/"
	w := httptest.NewRecorder()
	if !api.Handle(w, fixtureRequest("GET", base+"graph", "")) || w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	save := fixtureRequest("PUT", base+"graph", `{"relay_graph_version":1,"blocks":[{"id":"gw","type":"gateway_root"},{"id":"r","type":"tcp_relay","data":{"backend":"nginx","relay_id":"relay","target_id":"node"}},{"id":"entry","type":"entry_node","data":{"assigned_node_ids":["node"],"transport":"xhttp","security":"reality","advanced":{"port":443},"reality":{"dest":"entry.example:443","serverNames":["entry.example"]}}},{"id":"out","type":"internet"}],"edges":[{"id":"one","source_block_id":"gw","target_block_id":"r"},{"id":"two","source_block_id":"r","target_block_id":"entry"},{"id":"edge","source_block_id":"entry","target_block_id":"out"}]}`)
	save.Header.Set("X-Axottle-Graph-Stamp", w.Header().Get("X-Axottle-Graph-Stamp"))
	w = httptest.NewRecorder()
	if !api.Handle(w, save) || w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	var plan compiledPlanDoc
	service.lookupRelay = func(context.Context, string) ([]string, error) { return []string{"1.1.1.1"}, nil }
	if !api.Handle(w, fixtureRequest("POST", base+"compile", "{}")) || w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &plan) != nil || plan.Status != "compiled" || len(plan.RelayPaths) != 1 {
		t.Fatal("relay plan", w.Code, w.Body)
	}
	body, _ := json.Marshal(map[string]string{"expected_compile_plan_id": plan.ID, "expected_compile_revision": plan.Revision})
	apply := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		if !api.Handle(w, fixtureRequest("POST", base+"apply", string(body))) {
			t.Fatal("native Apply not handled")
		}
		return w
	}
	fixtureSQL(t, db, `UPDATE core_tcp_relays SET backend='systemd'`)
	prior := mutations.Load()
	if stale := apply(); stale.Code != 409 || mutations.Load() != prior {
		t.Fatal("changed service", stale.Code, stale.Body)
	}
	fixtureSQL(t, db, `UPDATE core_tcp_relays SET backend='nginx'`)
	fixtureSQL(t, db, `UPDATE nodes SET domain='other.example' WHERE id='relay'`)
	if stale := apply(); stale.Code != 409 || mutations.Load() != prior {
		t.Fatal("changed relay address", stale.Code, stale.Body)
	}
	fixtureSQL(t, db, `UPDATE nodes SET domain='relay.example' WHERE id='relay'`)
	service.lookupRelay = func(_ context.Context, host string) ([]string, error) {
		if host != "relay.example." {
			t.Fatal(host)
		}
		return []string{"1.1.1.2"}, nil
	}
	if stale := apply(); stale.Code < 400 || mutations.Load() != prior || !strings.Contains(stale.Body.String(), "relay.example") {
		t.Fatal("wrong DNS", stale.Code, stale.Body)
	}
	service.lookupRelay = func(_ context.Context, host string) ([]string, error) { return []string{"1.1.1.1"}, nil }
	expectRelay.Store(true)
	service.probeRelay = func(_ context.Context, b tcprelay.Binding) error {
		if b.ID != "relay" || b.Target != "node" || b.Backend != "nginx" {
			return fmt.Errorf("unreviewed relay")
		}
		return nil
	}
	if res := apply(); res.Code != 200 || observedPort.Load() != 8443 {
		t.Fatal("relay apply", res.Code, res.Body)
	}
	var delivered bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT FROM connection_bundles b JOIN connection_bundle_versions v ON b.active_version_id=v.id JOIN flow_generated_resources r ON r.version_id=v.id WHERE b.id='flow' AND r.metadata_json->>'tcp_relay_id'='relay' AND r.metadata_json->>'client_address'='relay.example' AND r.metadata_json->>'client_sni'='entry.example' AND r.metadata_json->>'node_id'='node' AND v.graph_snapshot_json->'blocks' @> '[{"type":"tcp_relay"}]')`).Scan(&delivered); err != nil || !delivered {
		t.Fatal("published path missing", err)
	}

	// Replace the previous TCP relay explicitly and check delivery of each route,
	// not just presence in the capability endpoint.
	expectRelay.Store(false)
	w = httptest.NewRecorder()
	if !api.Handle(w, fixtureRequest("GET", base+"graph", "")) || w.Code != 200 {
		t.Fatal(w.Code)
	}
	save = fixtureRequest("PUT", base+"graph", `{
 "relay_graph_version": 1,
 "blocks": [
  {
   "id": "gw",
   "type": "gateway_root"
  },
  {
   "id": "r",
   "type": "external_ingress",
   "data": {
    "address": "outside.example",
    "port": 7443,
    "forwarding": "dnat"
   }
  },
  {
   "id": "entry",
   "type": "entry_node",
   "data": {
    "assigned_node_ids": [
     "node"
    ],
    "transport": "xhttp",
    "security": "reality",
    "advanced": {
     "port": 443
    },
    "reality": {
     "dest": "entry.example:443",
     "serverNames": [
      "entry.example"
     ]
    }
   }
  },
  {
   "id": "out",
   "type": "internet"
  },
  {
   "id": "drop",
   "type": "blackhole",
   "data": {
    "response_type": "http"
   }
  },
  {
   "id": "proxy",
   "type": "external_proxy",
   "data": {
    "proxy_type": "http",
    "address": "proxy.example.org",
    "port": 8080
   }
  },
  {
   "id": "peer",
   "type": "external_transit_node",
   "data": {
    "vless_uri": "vless://ae04b420-a48b-4be0-97b5-bc8b537dbd25@v.example.org:443?security=tls"
   }
  }
 ],
 "edges": [
  {
   "id": "one",
   "source_block_id": "gw",
   "target_block_id": "r"
  },
  {
   "id": "two",
   "source_block_id": "r",
   "target_block_id": "entry"
  },
  {
   "id": "edge",
   "source_block_id": "entry",
   "target_block_id": "out"
  },
  {
   "id": "via-drop",
   "source_block_id": "entry",
   "target_block_id": "drop",
   "priority": 300,
   "condition": {
    "route_mode": "conditions",
    "conditions": [
     {
      "type": "domain",
      "values": [
       "drop.example.org"
      ]
     }
    ]
   }
  },
  {
   "id": "via-peer",
   "source_block_id": "entry",
   "target_block_id": "peer",
   "priority": 300,
   "condition": {
    "route_mode": "conditions",
    "conditions": [
     {
      "type": "domain",
      "values": [
       "peer.example.org"
      ]
     }
    ]
   }
  },
  {
   "id": "via-proxy",
   "source_block_id": "entry",
   "target_block_id": "proxy",
   "priority": 300,
   "condition": {
    "route_mode": "conditions",
    "conditions": [
     {
      "type": "domain",
      "values": [
       "proxy.example.org"
      ]
     }
    ]
   }
  }
 ]
}`)
	save.Header.Set("X-Axottle-Graph-Stamp", w.Header().Get("X-Axottle-Graph-Stamp"))
	w = httptest.NewRecorder()
	if !api.Handle(w, save) || w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	plan = compiledPlanDoc{}
	if !api.Handle(w, fixtureRequest("POST", base+"compile", "{}")) || w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &plan) != nil || plan.Status != "compiled" {
		t.Fatal("palette plan", w.Code, w.Body)
	}
	body, _ = json.Marshal(map[string]string{"expected_compile_plan_id": plan.ID, "expected_compile_revision": plan.Revision})
	if res := apply(); res.Code != 200 || observedPort.Load() != 7443 {
		t.Fatal("ingress apply", res.Code, res.Body)
	}
	found := map[string]bool{}
	for _, o := range sliceAny(saved.Config["outbounds"]) {
		out := cloneMap(o)
		if strings.HasPrefix(stringVal(out["tag"]), "graph-") {
			found[stringVal(out["protocol"])] = true
		}
	}
	if !found["http"] || !found["vless"] || !found["blackhole"] {
		t.Fatal("lost palette outputs in applied profile", found)
	}
}
