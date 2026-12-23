package flowtools

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/flowstore"
	"github.com/looksmm/AxottleV2-engine/runtime/pointjson"
	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func TestNativeCommandBoundary(t *testing.T) {
	db := engineFixture(t, "connection_bundles connection_bundle_versions connection_bundle_nodes flow_graphs flow_blocks flow_edges flow_compile_plans core_flow_apply_operations health_unit_status nodes node_ips node_groups node_group_members agents agent_tasks node_config_contributions flow_generated_resources audit_log remnawave_connections system_settings")
	ctx := t.Context()
	api := nativeengine.NewAPIPlane(db, nil)
	api.Commands = NativeCommands{Service: &LocalReality{Database: db}}
	if err := flowstore.Ensure(ctx, db); err != nil {
		t.Fatal(err)
	}
	fixtureSQL(t, db, tcprelaystore.Schema)
	fixtureSQL(t, db, `
 INSERT INTO connection_bundles(id,project_id,name,draft_version_id,active_version_id) VALUES ('f','project','Flow','d','a');
 INSERT INTO connection_bundle_versions(id,bundle_id,version_number,version_type) VALUES('a','f',1,'applied'),('d','f',2,'draft');
 INSERT INTO flow_graphs(id,bundle_id,version_id) VALUES('old','f','a');
 INSERT INTO flow_blocks(id,bundle_id,graph_id,type,data_json) VALUES('old-entry','f','old','entry_node','{}');
 INSERT INTO node_groups(id,name,project_id) VALUES('pool','Pool','project');
 INSERT INTO nodes(id,project_id,name,ip) VALUES('i','project','in','192.0.2.1'),('o','project','out','192.0.2.2');
 INSERT INTO node_ips(node_id,ip,family) VALUES('i','2001:db8::1','v6'),('o','2001:db8::2','v6');`)
	call := func(method, path, body, project string, code int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r := fixtureRequest(method, path, body)
		r.Header.Set("X-Axottle-Project", project)
		if !api.Handle(w, r) || w.Code != code {
			t.Fatalf("%s %s: %d %.250s", method, path, w.Code, w.Body.String())
		}
		return w
	}
	const base = "connection-units/f/"
	api.PointJSON = pointjson.New(db, nil)
	t.Cleanup(api.PointJSON.Close)
	for _, path := range []string{base + "xray-json", "flow-tools/xray-json/f"} {
		call("GET", path, "", "project", 200)
		call("GET", path, "", "other", 403)
		call("PUT", path, "{}", "project", 405)
		call("GET", path+"/no/such", "", "project", 404)
	}
	call("GET", base+"graph", "", "project", 404)
	call("GET", base+"compile-plan", "", "project", 200)
	fixtureSQL(t, db, `ALTER TABLE flow_compile_plans RENAME TO unavailable`)
	call("GET", base+"compile-plan", "", "project", 503)
	fixtureSQL(t, db, `ALTER TABLE unavailable RENAME TO flow_compile_plans`)
	call("POST", base+"compile", "{}", "project", 422)
	call("GET", base+"ipv6-cascades", "", "project", 404)
	call("GET", base+"resources", "", "wrong", 403)
	call("POST", base+"compile", "{}", "wrong", 403)
	call("POST", base+"apply", "{}", "wrong", 403)
	call("POST", base+"apply", "{}", "project", 400)
	call("GET", base+"apply", "", "project", 405)
	call("GET", "node-groups/pool/resources", "", "", 200)
	call("GET", "node-groups/pool/resources", "", "other", 403)
	fixtureSQL(t, db, `INSERT INTO flow_graphs(id,bundle_id,version_id) VALUES('g','f','d');
 INSERT INTO flow_blocks(id,bundle_id,graph_id,type,data_json) VALUES ('in','f','g','entry_node','{"assigned_node_ids":["i"]}'),('out','f','g','transit_node','{"assigned_node_ids":["o"]}');
 INSERT INTO flow_edges(id,bundle_id,graph_id,source_block_id,target_block_id,priority) VALUES('link','f','g','in','out',25)`)
	in, ok, err := loadDirectCompileInput(ctx, db, "project", "f")
	if err != nil || !ok || in.GraphID != "g" || len(in.Edges) != 1 || in.Edges[0].Priority != 25 {
		t.Fatal("failed to read draft", ok, err)
	}
	call("GET", base+"ipv6-cascades", "", "wrong", 403)
	w := call("GET", base+"ipv6-cascades", "", "project", 200)
	if !strings.Contains(w.Body.String(), "2001:db8::2") {
		t.Fatal(w.Body.String())
	}
	call("PUT", base+"ipv6-cascades", `{"mode":"enable"}`, "project", 200)
	var snap bool
	if err = db.QueryRow(`SELECT graph_snapshot_json->'blocks' @> '[{"id":"out","data":{"address":"2001:db8::2"}}]' AND graph_snapshot_json->'edges'->0->>'priority'='25' FROM connection_bundle_versions WHERE id='d'`).Scan(&snap); err != nil || !snap {
		t.Fatal("IPv6 update not in snapshot", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = lockCompileInput(ctx, tx, in); !errors.Is(err, errStaleDraft) {
		t.Fatal("concurrent change passed", err)
	}
	tx.Rollback()
	fixtureSQL(t, db, `UPDATE flow_blocks SET data_json=data_json || '{"cdn_provider":"yandex","cdn_family":"ipv4"}'::jsonb WHERE id='in';
 UPDATE nodes SET ip='1.2.3.4' WHERE id='o'; UPDATE nodes SET ip='1.2.3.5' WHERE id='i'`)
	w = call("GET", base+"ipv6-cascades", "", "project", 200)
	for _, want := range []string{`"current_address":"1.2.3.4"`, `"ipv6_enabled":false`, `"key":"out@o"`, `"pool_ipv6":true`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatal(w.Body.String())
		}
	}
	call("PUT", base+"ipv6-cascades", `{"mode":"disable"}`, "project", 409)
	fixtureSQL(t, db, `UPDATE admins SET permissions='["connection_units.view"]'`)
	call("GET", base+"xray-json", "", "project", 403)
	call("GET", "flow-tools/xray-json/f", "", "project", 403)
	w = call("GET", base+"resources", "", "project", 200)
	if strings.Contains(w.Body.String(), "listeners") || !strings.Contains(w.Body.String(), `"can_edit":false`) {
		t.Fatal("view-only resources", w.Body.String())
	}
	call("POST", base+"compile", "{}", "project", 403)
	call("POST", base+"apply", "{}", "project", 403)
	call("PUT", base+"configurator", `{"fingerprint":"ios"}`, "project", 403)
	call("PUT", base+"ipv6-cascades", `{"mode":"disable"}`, "project", 403)
}

func TestNativeReadsAndSiteInspection(t *testing.T) {
	db := engineFixture(t, "nodes node_existing_selfsteal agents agent_tasks node_groups connection_bundles search_hits")
	api := nativeengine.NewAPIPlane(db, nil)
	fixtureSQL(t, db, `INSERT INTO nodes(id,project_id,name,ip) VALUES('n','project','Node','192.0.2.1');
 INSERT INTO connection_bundles(id,project_id,name) VALUES('f','project','Flow');`)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		api.Handle(w, fixtureRequest(method, path, body))
		return w
	}
	expect := func(w *httptest.ResponseRecorder, code int) {
		t.Helper()
		if w.Code != code {
			t.Fatalf("want %d, got %d: %.200s", code, w.Code, w.Body.String())
		}
	}
	const url = "nodes/n/selfsteal/existing"
	const data = `{"service":"nginx.service","path":"/etc/nginx/nginx.conf","label":"Primary"}`
	expect(call("PUT", url, `{"service":"nginx.service","path":"/tmp/test"}`), 400)
	expect(call("PUT", url, data), 503)
	fixtureSQL(t, db, `INSERT INTO agents(id,node_id,auth_token_hash,auth_token_prefix,status) VALUES('a','n','fake','prefix','online')`)
	check := func(method, path, body string, valid, stale bool) *httptest.ResponseRecorder {
		t.Helper()
		ch := make(chan *httptest.ResponseRecorder, 1)
		go func() { ch <- call(method, path, body) }()
		var id string
		for i := 0; i < 140; i++ {
			select {
			case w := <-ch:
				t.Fatalf("unexpected early reply %d %.140s", w.Code, w.Body.String())
			default:
			}
			if db.QueryRow(`SELECT id FROM agent_tasks WHERE status='pending' AND kind='webserver.config' AND node_id='n' AND payload_json->>'action'='inspect'`).Scan(&id) == nil {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if id == "" {
			t.Fatal("missing inspection")
		}
		if stale {
			fixtureSQL(t, db, `UPDATE node_existing_selfsteal SET revision='other',label='concurrent'`)
		}
		fixtureSQL(t, db, `UPDATE agent_tasks SET status='succeeded',result_json=jsonb_build_object('content','private-config','service','nginx.service','path','/etc/nginx/nginx.conf','revision',repeat('a',64),'valid',$2::boolean) WHERE id=$1`, id, valid)
		w := <-ch
		if strings.Contains(w.Body.String(), "private-config") {
			t.Fatal("configuration leaked")
		}
		return w
	}
	expect(check("PUT", url, data, false, false), 422)
	expect(check("PUT", url, data, true, false), 200)
	expect(check("POST", url+"/inspect", "{}", false, true), 409)
	w := check("POST", url+"/inspect", "{}", false, false)
	expect(w, 200)
	if !strings.Contains(w.Body.String(), `"valid":false`) || !strings.Contains(w.Body.String(), "concurrent") {
		t.Fatal(w.Body.String())
	}
	expect(call("GET", "search?project_id=other", ""), 403)
	fixtureSQL(t, db, `UPDATE admins SET permissions='["connection_units.view"]'`)
	expect(call("PUT", url, data), 403)
	w = call("GET", "search", "")
	expect(w, 200)
	if strings.Contains(w.Body.String(), "192.0.2.1") || !strings.Contains(w.Body.String(), "Flow") || !strings.Contains(w.Body.String(), `"url":"/new/connection-units/f"`) {
		t.Fatal(w.Body.String())
	}
	fixtureSQL(t, db, `ALTER TABLE node_groups RENAME TO unavailable`)
	expect(call("GET", "search", ""), 503)
}

func TestNativeInventoryRemnawaveFailures(t *testing.T) {
	db := engineFixture(t, "remnawave_connections")
	api := nativeengine.NewAPIPlane(db, nil)
	check := func(path string, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		if !api.Handle(w, fixtureRequest("GET", path, "")) || w.Code != code || strings.Contains(w.Body.String(), "mock-key") || code != 200 && strings.Contains(w.Body.String(), `"items":[]`) {
			t.Fatalf("%s want %d got %d %.120s", path, code, w.Code, w.Body.String())
		}
	}
	const squads = "remnawave/internal-squads"
	check(squads, 200)
	check(squads+"?connection_id=other", 404)
	var state atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch state.Load() {
		case 0:
			http.Error(w, "mock-key", 500)
		case 1:
			fmt.Fprint(w, `{"response":{}}`)
		case 2:
			if r.URL.Path == "/api/nodes" {
				fmt.Fprint(w, `{"response":[]}`)
			} else {
				fmt.Fprint(w, `{"response":{"configProfiles":[],"internalSquads":[]}}`)
			}
		}
	}))
	defer server.Close()
	fixtureSQL(t, db, `INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted) VALUES($1,'project','Demo',$2,'mock-key')`, fmt.Sprintf("rw%d", time.Now().UnixNano()), server.URL)
	for i, code := range []int{502, 502, 200} {
		state.Store(int32(i))
		for _, p := range []string{squads, "remnawave/nodes", "remnawave/config-profiles"} {
			check(p, code)
		}
	}
	fixtureSQL(t, db, `UPDATE admins SET permissions='[]'`)
	for _, p := range []string{squads, "remnawave/nodes", "remnawave/config-profiles", "connection-units/f/versions", "connection-units/f/versions/v", "connection-units/node-occupancies", "node-groups/p", "health/summary", "nodes/i/domains", "health/actions"} {
		check(p, 403)
	}
}
