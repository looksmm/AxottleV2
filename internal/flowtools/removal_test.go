package flowtools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/flowstore"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

const removalTables = "connection_bundles connection_bundle_versions connection_bundle_nodes flow_graphs flow_blocks flow_edges core_flow_apply_operations health_unit_status nodes node_ips node_config_contributions flow_generated_resources audit_log remnawave_connections service_identities node_group_members node_groups flow_balancers agents"

func removalAPI(t *testing.T, api *nativeengine.APIPlane) func(string, string, string, int) map[string]any {
	t.Helper()
	return func(method, path, body string, want int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		if !api.Handle(w, fixtureRequest(method, path, body)) || w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		var doc map[string]any
		if e := json.Unmarshal(w.Body.Bytes(), &doc); e != nil {
			t.Fatal(e)
		}
		return doc
	}
}

func TestRemovalDraftAndPoint(t *testing.T) {
	db := engineFixture(t, removalTables)
	api := nativeengine.NewAPIPlane(db, nil)
	s := LocalReality{Database: db}
	api.FlowRemoval = s.RemoveFlow
	call := removalAPI(t, api)
	fixtureSQL(t, db, `INSERT INTO connection_bundles(id,name,project_id,draft_version_id,ownership) VALUES('flow','Point','project','draft','managed_by_flow_builder');
 INSERT INTO connection_bundle_versions(id,bundle_id,version_number,version_type,graph_snapshot_json) VALUES('draft','flow',1,'draft','{}');
 INSERT INTO node_groups(id,project_id,name,type,description,policy_json,graph_json) VALUES('point','project','Point','transit_pool','keep','{"strategy":"leastPing"}','{"edges":[],"blocks":[]}');
 INSERT INTO flow_graphs(id,bundle_id,version_id) VALUES('g','flow','draft');
 INSERT INTO flow_blocks(id,bundle_id,graph_id,type,position_x,position_y,data_json) VALUES('a','flow','g','transit_node',0,0,'{"node_group_id":"point"}'),('b','flow','g','transit_node',1,1,'{"node_group_id":"point"}')`)
	const pool = "node-groups/point"
	const unit = "connection-units/flow"
	for _, path := range []string{pool, unit + "/delete-preview"} {
		req := fixtureRequest("GET", path, "")
		req.Header.Set("X-Axottle-Project", "different")
		w := httptest.NewRecorder()
		if !api.Handle(w, req) || w.Code != 403 {
			t.Fatalf("project isolation %s %d", path, w.Code)
		}
	}
	flow := call("GET", unit, "", 200)
	edit := fmt.Sprintf(`{"name":"Other","expected_updated_at":"%s"}`, flow["updated_at"])
	call("PATCH", unit, edit, 200)
	call("PATCH", unit, edit, 409)
	call("PATCH", unit, `{"name":"  "}`, 400)
	call("PATCH", unit, fmt.Sprintf(`{"name":%q}`, flow["name"]), 200)
	first := call("GET", pool, "", 200)
	if first["flow_usage_count"] != float64(1) {
		t.Fatal(first)
	}
	call("DELETE", pool, "", 409)
	call("PATCH", pool, `{"name":"   "}`, 400)
	rename := fmt.Sprintf(`{"name":" Warsaw ","revision":"%s"}`, first["revision"])
	after := call("PATCH", pool, rename, 200)
	if after["name"] != "Warsaw" || after["description"] != "keep" || removalHash(after["graph"]) != removalHash(first["graph"]) || removalHash(after["policy"]) != removalHash(first["policy"]) {
		t.Fatal(after)
	}
	call("PATCH", pool, rename, 409)
	fixtureSQL(t, db, `DELETE FROM flow_blocks;
 INSERT INTO connection_bundle_versions(id,bundle_id,version_number,version_type,graph_snapshot_json) VALUES('live','flow',2,'applied','{"blocks":[{"data":{"node_group_id":"point"}}]}');
 UPDATE connection_bundles SET active_version_id='live'`)
	call("DELETE", pool, "", 409)
	if d := call("GET", pool, "", 200); d["flow_usage_count"] != float64(1) {
		t.Fatal(d)
	}
	fixtureSQL(t, db, `UPDATE connection_bundles SET active_version_id=NULL`)
	call("DELETE", pool+"?revision="+first["revision"].(string), "", 409)
	call("DELETE", pool, "", 409)
	fixtureSQL(t, db, `INSERT INTO flow_balancers (id,name,node_group_id,project_id) VALUES('b','B','point','project')`)
	if d := call("GET", pool, "", 200); d["balancer_usage_count"] != float64(1) {
		t.Fatal(d)
	}
	call("DELETE", pool+"?revision="+after["revision"].(string), "", 409)
	fixtureSQL(t, db, `DELETE FROM flow_balancers WHERE id='b'`)
	call("DELETE", pool+"?revision="+after["revision"].(string), "", 200)
	call("GET", pool, "", 404)
	var updated time.Time
	if e := db.QueryRow("SELECT updated_at FROM flow_graphs WHERE id='g'").Scan(&updated); e != nil {
		t.Fatal(e)
	}
	graph := fixtureRequest("PUT", unit+"/graph", `{"blocks":[{"id":"a","type":"transit_node","data":{"node_group_id":"point"}}]}`)
	graph.Header.Set("X-Axottle-Graph-Stamp", "g@"+updated.Format(time.RFC3339Nano))
	w := httptest.NewRecorder()
	if !api.Handle(w, graph) || w.Code != 409 || !strings.Contains(w.Body.String(), "pool.missing") {
		t.Fatalf("orphaned block %d %s", w.Code, w.Body)
	}
	call("DELETE", unit, "", 409)
	prev := call("GET", unit+"/delete-preview", "", 200)
	if prev["applied"] != false {
		t.Fatal(prev)
	}
	fixtureSQL(t, db, `UPDATE connection_bundles SET name='Other'`)
	call("DELETE", unit+"?revision="+prev["revision"].(string), "", 409)
	prev = call("GET", unit+"/delete-preview", "", 200)
	call("DELETE", unit+"?revision="+prev["revision"].(string), "", 200)
	call("GET", unit, "", 404)
}

func TestRemovalAppliedResumesAndPreservesPeers(t *testing.T) {
	db := engineFixture(t, removalTables)
	api := nativeengine.NewAPIPlane(db, nil)
	svc := LocalReality{Database: db}
	api.FlowRemoval = svc.RemoveFlow
	call := removalAPI(t, api)
	const flow = "12345678-unit"
	const unit = "connection-units/" + flow
	const hostID = "11111111-2222-4333-8444-555555555555"
	const hiddenID = "22222222-2222-4333-8444-555555555555"
	const profileID = "33333333-2222-4333-8444-555555555555"
	const templateID = "44444444-2222-4333-8444-555555555555"
	const inID = "55555555-2222-4333-8444-555555555555"
	const vless = "66666666-2222-4333-8444-555555555555"
	const peer = "77777777-2222-4333-8444-555555555555"
	const squad = "88888888-2222-4333-8444-555555555555"
	name := clientTemplateName(flow, ConfiguratorModeInjectHosts)
	route := flowVlessRouteID(flow)
	host := remnaHostSummary{UUID: hostID, Remark: "Public", TemplateUUID: templateID, VlessRouteID: &route}
	host.Inbound.ProfileUUID = profileID
	host.Inbound.InboundUUID = inID
	hidden := remnaHostSummary{UUID: hiddenID, Remark: injectHostPrefix(flow) + "r_node", IsHidden: true, Inbound: host.Inbound}
	hosts := []remnaHostSummary{host, hidden, {UUID: peer, Remark: "Shared", Inbound: host.Inbound}}
	user := systemUser{ID: 52, Username: serviceName(flow), VlessUUID: vless, Status: "ACTIVE", ExpireAt: time.Now().Add(time.Hour), ActiveInternalSquads: []remnaSquadRef{{UUID: squad, Name: "System"}}}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{"inbounds":[{"tag":"entry"}],"outbounds":[{"protocol":"blackhole","tag":"BLOCK"},{"protocol":"vless","tag":"transit-member-mine","settings":{"vnext":[{"users":[{"id":"%s"}]}]}},{"protocol":"vless","tag":"transit-member-peer","settings":{"id":"%s"}}],"routing":{"balancers":[{"tag":"pool-selector-mine","selector":["transit-member-mine"]}],"rules":[{"vlessRoute":"%d","balancerTag":"pool-selector-mine"},{"outboundTag":"transit-member-peer"}]},"observatory":{"subjectSelector":["transit-member-mine","transit-member-peer"]}}`, vless, peer, route)), &cfg); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var deleted []string
	var failed, gone, tplGone, borrowed bool
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var body any
		switch r.Method + " " + r.URL.Path {
		case "GET /api/hosts":
			body = hosts
		case "GET /api/subscription-templates":
			list := []map[string]string{}
			if !tplGone {
				list = append(list, map[string]string{"uuid": templateID, "templateType": "XRAY_JSON", "name": name})
			}
			body = map[string]any{"templates": list}
		case "GET /api/subscription-templates/" + templateID:
			body = map[string]any{"uuid": templateID, "name": name, "templateType": "XRAY_JSON", "templateJson": map[string]string{"pattern": "^" + injectHostPrefix(flow) + "r_"}}
		case "GET /api/external-squads":
			if borrowed {
				body = map[string]any{"total": 1, "externalSquads": []any{map[string]string{"templateUuid": templateID}}}
			} else {
				body = map[string]any{"total": 0, "externalSquads": []any{}}
			}
		case "GET /api/config-profiles/" + profileID:
			body = remnaConfigProfile{UUID: profileID, Name: "axottle-entry-test", Config: cfg}
		case "GET /api/users/by-username/" + user.Username, "GET /api/users/52":
			if gone {
				http.Error(w, `{"errorCode":"A063"}`, 404)
				return
			}
			body = user
		case "GET /api/internal-squads/" + squad:
			body = map[string]any{"name": "System", "uuid": squad, "inbounds": []any{}, "info": map[string]int{"membersCount": 1}}
		case "DELETE /api/hosts/" + hostID, "DELETE /api/hosts/" + hiddenID:
			id := strings.TrimPrefix(r.URL.Path, "/api/hosts/")
			if id == hiddenID && !failed {
				failed = true
				w.WriteHeader(503)
				return
			}
			deleted = append(deleted, id)
			hosts = slices.DeleteFunc(hosts, func(h remnaHostSummary) bool { return h.UUID == id })
		case "DELETE /api/subscription-templates/" + templateID:
			tplGone = true
		case "PATCH /api/config-profiles":
			var patch remnaConfigProfile
			if json.NewDecoder(r.Body).Decode(&patch) != nil || patch.UUID != profileID {
				t.Error("wrong patch")
			}
			cfg = patch.Config
			body = patch
		case "DELETE /api/users/52":
			gone = true
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"response": body})
	}))
	defer mock.Close()
	fixtureSQL(t, db, `INSERT INTO remnawave_connections(id,name,api_url,api_token_encrypted,project_id) VALUES('conn','local',$1,'fake','project')`, mock.URL)
	fixtureSQL(t, db, `INSERT INTO connection_bundles(id,name,project_id,active_version_id,ownership) VALUES('12345678-unit','Example','project','live','managed_by_flow_builder')`)
	fixtureSQL(t, db, `INSERT INTO nodes(id,project_id,name,ip,domain) VALUES('node','project','node','192.0.2.1','node.example')`)
	fixtureSQL(t, db, `INSERT INTO flow_generated_resources(id,bundle_id,version_id,resource_type,resource_id,ownership,last_synced_at,metadata_json) VALUES
 ('host',$1,'live','remnawave_host',$2,'managed_by_flow_builder',now(),jsonb_build_object('connection_id','conn','role','standard','profile_uuid',$3::text,'inbound_uuid',$4::text)),
 ('profile',$1,'live','remnawave_config_profile',$3,'managed_by_flow_builder',now(),'{"connection_id":"conn","role":"entry","node_id":"node","name":"axottle-entry-test","ha_nodes":["ha1"]}')`, flow, hostID, profileID, inID)
	if err := flowstore.BindSystem(t.Context(), db, "project", "conn", squad); err != nil {
		t.Fatal(err)
	}
	reg, err := flowstore.LoadSystem(t.Context(), db, "project", "conn")
	if err != nil {
		t.Fatal(err)
	}
	if err = flowstore.RecordSystem(t.Context(), db, reg, flowconfig.SystemMember{Flow: flow, Username: user.Username, UserID: 52, Inbounds: []string{}}); err != nil {
		t.Fatal(err)
	}
	preview := func() map[string]any { return call("GET", unit+"/delete-preview", "", 200) }
	w := httptest.NewRecorder()
	svc.RemoveFlow(w, fixtureRequest("GET", unit+"/delete-preview", ""), "project", flow, "fixture", false)
	if w.Code != 403 {
		t.Fatal("applied removal missing apply guard")
	}
	var tasks []string
	svc.ReadTask = func(*http.Request, string, any) int { t.Fatal("unexpected async poll"); return 500 }
	svc.PostTask = func(_ *http.Request, path string, raw, target any) int {
		req := raw.(map[string]any)
		kind := req["kind"].(string)
		tasks = append(tasks, kind)
		body := req["payload"].(map[string]any)
		if path != "/api/v1/nodes/ha1/agent/tasks" || (kind != "haproxy.status" && body["flow_id"] != flow) {
			t.Fatal(path, kind)
		}
		if kind == "haproxy.apply" && len(body["contributions"].([]haContribution)) != 0 {
			t.Fatal("deletion must remove only this Flow")
		}
		result, _ := json.Marshal(map[string]any{"installed": true, "ready": true, "verified": true, "applied_hash": body["desired_hash"], "transaction_token": "test"})
		if kind == "haproxy.commit" || kind == "haproxy.rollback" {
			result = []byte(`{"committed":true,"rolled_back":true}`)
		}
		*target.(*firewallTask) = firewallTask{ID: "test", Node: "ha1", Kind: kind, Status: "succeeded", Result: result}
		return 201
	}
	before := preview()
	if len(before["hosts"].([]any)) != 2 || before["account"] != user.Username {
		t.Fatal(before)
	}
	mu.Lock()
	borrowed = true
	mu.Unlock()
	call("DELETE", unit+"?revision="+before["revision"].(string), "", 409)
	mu.Lock()
	borrowed = false
	if len(deleted) != 0 {
		t.Error("modified resources with a shared external template")
	}
	mu.Unlock()
	call("DELETE", unit+"?revision="+before["revision"].(string), "", 409)
	if !slices.Equal(tasks, []string{"haproxy.status", "haproxy.inspect", "haproxy.apply", "haproxy.rollback"}) {
		t.Fatal(tasks)
	}
	tasks = nil
	next := preview()
	if next["resuming"] != true || len(next["hosts"].([]any)) != 1 {
		t.Fatal(next)
	}
	call("DELETE", unit+"?revision="+next["revision"].(string), "", 200)
	call("GET", unit, "", 404)
	if !slices.Equal(tasks, []string{"haproxy.status", "haproxy.inspect", "haproxy.apply", "haproxy.commit"}) {
		t.Fatal(tasks)
	}
	mu.Lock()
	defer mu.Unlock()
	raw, _ := json.Marshal(cfg)
	if !slices.Equal(deleted, []string{hostID, hiddenID}) || !tplGone || !gone || len(hosts) != 1 || hosts[0].UUID != peer || strings.Contains(string(raw), "mine") || !strings.Contains(string(raw), peer) || len(sliceAny(cfg["inbounds"])) != 1 {
		t.Fatal("cleanup failed or damaged shared resources", deleted, string(raw))
	}
}
