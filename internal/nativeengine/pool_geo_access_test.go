package nativeengine

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPoolGeoAccess(t *testing.T) {
	f := newAgentModeFixture(t)
	for _, table := range strings.Fields("node_groups node_group_members flow_blocks flow_graphs flow_balancers connection_bundles connection_bundle_versions core_flow_apply_operations") {
		f.exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	f.exec(`INSERT INTO node_groups(id,project_id,name,type) VALUES ('pool','p','Pool','transit_pool');
 INSERT INTO node_group_members(node_id,group_id) VALUES('n','pool');
 UPDATE agents SET role='node',status='online',last_heartbeat_at=now() WHERE id='a'`)
	type response struct {
		CanCheck *bool `json:"can_check"`
		Members  []PoolGeoMember
		Started  int
	}
	project := "p"
	request := func(body string, want int) response {
		t.Helper()
		path, method := "/api/v1/node-groups/pool/geo", "GET"
		if body != "" {
			path += "/check"
			method = "POST"
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set(nativeSessionHeader, "mode-session")
		req.Header.Set("X-Axottle-Project", project)
		w := httptest.NewRecorder()
		if !f.Handle(w, req) || w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		var data response
		if want == 200 && (json.Unmarshal(w.Body.Bytes(), &data) != nil || data.CanCheck == nil || len(data.Members) != 1) {
			t.Fatal(w.Body.String())
		}
		return data
	}
	check := func(body string, permission, eligible bool, started int) {
		t.Helper()
		got := request(body, 200)
		if *got.CanCheck != permission || got.Members[0].CanCheck != eligible || got.Started != started {
			t.Fatalf("group=%t member=%+v started=%d", *got.CanCheck, got.Members[0], got.Started)
		}
	}
	check("", true, true, 0)
	project = "other"
	request("", 403)
	request("{}", 403)
	request(`{"node_id":"n"}`, 403)
	project = "p"
	f.exec(`UPDATE admins SET permissions='["nodes.view"]'`)
	check("", false, false, 0)
	request("{}", 403)
	request(`{"node_id":"n"}`, 403)
	f.exec(`UPDATE admins SET permissions='["nodes.operate"]'`)
	request("", 403)
	request("{}", 403)
	request(`{"node_id":"n"}`, 403)
	f.exec(`UPDATE admins SET permissions='["nodes.view","nodes.operate"]'`)
	for _, bad := range []string{"{", "null", `{"node_id":""}`, `{"node":"n"}`} {
		request(bad, 400)
	}
	request(`{"node_id":"absent"}`, 404)
	for _, state := range []string{
		"UPDATE nodes SET management_mode='agentless' WHERE id='n'",
		"UPDATE nodes SET management_mode='axottle_managed' WHERE id='n'; UPDATE agents SET status='offline'",
		"UPDATE agents SET status='online'; UPDATE node_group_members SET drained=true",
		"UPDATE node_group_members SET drained=false, enabled=false",
	} {
		f.exec(state)
		check("", true, false, 0)
		check(`{"node_id":"n"}`, true, false, 0)
		check("{}", true, false, 0)
	}
	f.exec("UPDATE node_group_members SET enabled=true")
	check("", true, true, 0)
	check(`{"node_id":"n"}`, true, false, 1)
	check("{}", true, false, 0)
	f.check("SELECT count(*)=1 FROM node_egress_region_checks WHERE state='pending'")
}
