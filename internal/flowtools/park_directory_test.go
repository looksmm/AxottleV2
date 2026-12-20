package flowtools

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func parkCall(t *testing.T, api *nativeengine.APIPlane, method, path, body string, want int) string {
	t.Helper()
	w := httptest.NewRecorder()
	r := fixtureRequest(method, "connection-units/"+path, body)
	if !api.Handle(w, r) || w.Code != want {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
	}
	return w.Body.String()
}

func TestProxyParkState(t *testing.T) {
	db := engineFixture(t, "proxy_park_items proxy_park_groups")
	api := nativeengine.NewAPIPlane(db, nil)
	const route = "proxy-park/items"
	const config = `{"name":"ex","proxy_type":"http","address":"edge.example.org","port":8080`
	var p struct {
		ID, Version string
		Enabled     bool
	}
	post := parkCall(t, api, "POST", route, config+`,"enabled":false}`, 200)
	if json.Unmarshal([]byte(post), &p) != nil || p.Enabled || p.ID == "" || p.Version == "" {
		t.Fatal(post)
	}
	path := route + "/" + p.ID
	if !strings.Contains(parkCall(t, api, "POST", route, config+"}", 409), "адресом") {
		t.Fatal("missing proxy conflict message")
	}
	parkCall(t, api, "POST", "proxy-park/groups", `{"name":"Group"}`, 200)
	parkCall(t, api, "POST", "proxy-park/groups", `{"name":"Group"}`, 409)
	assertEnabled := func(want bool) {
		t.Helper()
		var got bool
		if e := db.QueryRow("SELECT enabled FROM proxy_park_items WHERE id=$1", p.ID).Scan(&got); e != nil || got != want {
			t.Fatal(e, got)
		}
	}
	assertEnabled(false)
	parkCall(t, api, "PUT", path, config+"}", 200)
	assertEnabled(false)
	parkCall(t, api, "PUT", path, config+`,"enabled":true,"version":"`+p.Version+`"}`, 409)
	parkCall(t, api, "PUT", path, config+`,"enabled":true}`, 200)
	assertEnabled(true)
	fixtureSQL(t, db, `UPDATE proxy_park_items SET health_status='healthy',latency_ms=145,last_checked_at=now(),public_ip='192.0.2.1',last_error='old'`)
	parkCall(t, api, "PUT", path, strings.Replace(config, "ex\"", "new\"", 1)+"}", 200)
	if !strings.Contains(strings.ReplaceAll(parkCall(t, api, "GET", route, "", 200), " ", ""), `"latency_ms":145`) {
		t.Fatal("rename lost measurement")
	}
	parkCall(t, api, "PUT", path, strings.Replace(config, "edge.", "new.", 1)+"}", 200)
	var reset bool
	if err := db.QueryRow(`SELECT health_status='unknown' AND latency_ms IS NULL AND last_checked_at IS NULL AND public_ip='' AND last_error='' FROM proxy_park_items`).Scan(&reset); err != nil || !reset {
		t.Fatal("stale measurement", err)
	}
	parkCall(t, api, "PUT", path, config+`,"enabled":false}`, 200)
	assertEnabled(false)
	parkCall(t, api, "POST", path+"/check", "{}", 404)
	_, versions, err := readPark(t.Context(), db, "project", resourceKeys{"proxy:" + p.ID: ""})
	if err != nil || versions["proxy:"+p.ID] != "" {
		t.Fatal("disabled proxy available to compiler", err)
	}
	var current string
	if err := db.QueryRow(`SELECT extract(epoch from updated_at)::text FROM proxy_park_items WHERE id=$1`, p.ID).Scan(&current); err != nil {
		t.Fatal(err)
	}
	// Two operators edit the same revision. A stale write must not overwrite
	// the result, regardless of which request obtains the row lock first.
	start := make(chan struct{})
	statuses := make(chan int, 2)
	for _, name := range []string{"First", "Second"} {
		go func() {
			<-start
			w := httptest.NewRecorder()
			payload := strings.Replace(config, `"ex"`, `"`+name+`"`, 1) + `,"version":"` + current + `"}`
			api.Handle(w, fixtureRequest("PUT", "connection-units/"+path, payload))
			statuses <- w.Code
		}()
	}
	close(start)
	first, second := <-statuses, <-statuses
	if !(first == 200 && second == 409 || first == 409 && second == 200) {
		t.Fatalf("concurrent saves: %d and %d", first, second)
	}
	assertEnabled(false)
	fixtureSQL(t, db, `UPDATE admins SET permissions='["connection_units.edit"]'`)
	parkCall(t, api, "GET", route, "", 200)
	parkCall(t, api, "POST", path+"/check", "{}", 403)
}

func TestParkDirectory(t *testing.T) {
	db := engineFixture(t, `proxy_park_items haproxy_park_resources nodes connection_bundles connection_bundle_versions
 flow_compile_plans node_groups flow_blocks flow_graphs core_flow_apply_operations`)
	api := nativeengine.NewAPIPlane(db, nil)
	fixtureSQL(t, db, `INSERT INTO nodes(id,project_id,name,ip,domain) VALUES('node-ne1','project','ha','192.0.2.2','ha.example.org')`)
	const ha = "haproxy-park/resources"
	const instance = `{"name":"edge","kind":"instance","version":1,"spec":{"instance":{"node_id":"node-ne1","address":"ha.example.org","listeners":[{"id":"https","port":8443}]}}}`
	parkCall(t, api, "POST", ha, strings.Replace(instance, "8443", "70000", 1), 400)
	parkCall(t, api, "POST", ha, strings.Replace(instance, "8443", "8443},{\"id\":\"next\",\"port\":8443", 1), 400)
	var edge, pool struct{ ID string }
	if err := json.Unmarshal([]byte(parkCall(t, api, "POST", ha, instance, 200)), &edge); err != nil {
		t.Fatal(err)
	}
	member := `{"instance_id":"` + edge.ID + `","listener_id":"https"}`
	group := `{"name":"Pool","kind":"pool","spec":{"pool":{"members":[` + member + `]}}}`
	parkCall(t, api, "POST", ha, strings.Replace(group, "https", "gone", 1), 400)
	parkCall(t, api, "POST", ha, strings.Replace(group, member, member+","+member, 1), 400)
	if err := json.Unmarshal([]byte(parkCall(t, api, "POST", ha, group, 200)), &pool); err != nil {
		t.Fatal(err)
	}
	parkCall(t, api, "PUT", ha+"/"+edge.ID, strings.Replace(instance, `"https"`, `"replaced"`, 1), 400)
	fixtureSQL(t, db, `INSERT INTO proxy_park_items(id,name,address,port,proxy_type,project_id) VALUES('p','example','p.example.org',80,'http','project'),('private','private','hidden.example.org',8080,'socks','elsewhere');
 INSERT INTO node_groups(id,name,graph_json,project_id) VALUES('g','Group','{"blocks":[{"type":"external_proxy","data":{"proxy_park_item_id":"p"}}]}','project');
 INSERT INTO connection_bundles(id,project_id,name,active_version_id,draft_version_id) VALUES('f','project','One','a','d'),('f2','project','Two',NULL,'d2'),('other','elsewhere','Private',NULL,'d3')`)
	fixtureSQL(t, db, fmt.Sprintf(`INSERT INTO flow_compile_plans(id,bundle_id,version_id,summary_json) VALUES('plan','f','d','{"palette":{"resources":{"ha:%s":"1","ha:%s":"1","proxy:private":"0"}}}');
 INSERT INTO connection_bundle_versions(id,bundle_id,version_type,version_number,graph_snapshot_json,compile_plan_id) VALUES
 ('a','f','applied',1,'{"blocks":[{"type":"transit_node","data":{"node_group_id":"g"}}]}','plan'),
 ('d','f','draft',2,'{"blocks":[{"type":"l4_relay","data":{"haproxy_resource_id":"%s"}},{"type":"l4_relay","data":{"haproxy_resource_id":"%s"}},{"type":"transit_node","data":{"node_group_id":"g"}}]}',NULL),
 ('d2','f2','draft',1,'{"blocks":[]}',NULL),
 ('d3','other','draft',1,'{"blocks":[{"type":"external_proxy","data":{"proxy_park_item_id":"p"}}]}',NULL),
 ('old','f2','applied',2,'{"blocks":[{"type":"external_proxy","data":{"proxy_park_item_id":"p"}}]}',NULL);
 INSERT INTO core_flow_apply_operations(project_id,flow_id,plan_id,revision,draft_id,status,source_graph) VALUES('project','f2','pending','r','d2','reconciliation_required','{"blocks":[{"type":"external_proxy","data":{"proxy_park_item_id":"p"}}]}')`, edge.ID, pool.ID, pool.ID, pool.ID))
	const url = "resource-park/usage"
	body := parkCall(t, api, "GET", url, "", 200)
	var response struct {
		Links []struct {
			Name, Resource                     string
			Active, Draft, Pending, Unverified bool
		}
	}
	if json.Unmarshal([]byte(body), &response) != nil || len(response.Links) != 4 || strings.Contains(body, "private") || strings.Contains(body, "example.org") {
		t.Fatal(body)
	}
	for _, link := range response.Links {
		if link.Unverified || link.Active != strings.HasPrefix(link.Resource, "ha:") || link.Draft != (link.Name == "One") || link.Pending != (link.Name == "Two") {
			t.Fatal(body)
		}
	}
	fixtureSQL(t, db, `UPDATE admins SET permissions='["connection_units.edit"]'`)
	parkCall(t, api, "GET", ha, "", 200)
	parkCall(t, api, "POST", ha, instance, 403)
	fixtureSQL(t, db, `UPDATE admins SET permissions='["connection_units.view"]'`)
	parkCall(t, api, "GET", url, "", 403)
	parkCall(t, api, "GET", ha, "", 403)
}
