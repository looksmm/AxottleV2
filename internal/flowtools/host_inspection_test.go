package flowtools

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

const (
	inspectUUID    = "11111111-2222-4333-ba44-555555555555"
	inspectProfile = "22222222-2222-4333-ba44-555555555555"
	inspectInbound = "33333333-2222-4333-ba44-555555555555"
	inspectSample  = `{"uuid":"` + inspectUUID + `","address":"entry.example","port":443,"sni":"sni.example","host":null,
 "inbound":{"configProfileUuid":"` + inspectProfile + `","configProfileInboundUuid":"` + inspectInbound + `"},
 "isDisabled":false,"isHidden":false,"remark":"not-for-ui","xhttpExtraParams":{"unrelated":"not-for-ui"}}`
)

func TestInspectHostComparison(t *testing.T) {
	expected := appliedHost{
		UUID: inspectUUID, Node: "n", Profile: inspectProfile, Inbound: inspectInbound,
		Address: "entry.example", Port: "443", SNI: sql.NullString{String: "sni.example", Valid: true}, Host: sql.NullString{Valid: true},
	}
	for _, tc := range []struct{ name, was, now, status string }{
		{"address", "entry.example", "new.example", "different"},
		{"port", ":443", ":8443", "different"},
		{"sni", "sni.example", "new.example", "different"},
		{"host", `"host":null`, `"host":"old.example"`, "different"},
		{"host", `"host":null`, `"host":"cdn.example:443"`, "different"},
		{"host", `"host":null`, `"host":""`, "match"},
		{"profile_uuid", inspectProfile, inspectInbound, "different"},
		{"inbound_uuid", inspectInbound, inspectProfile, "different"},
		{"hidden", `"isHidden":false`, `"isHidden":true`, "different"},
		{"disabled", `"isDisabled":false`, `"isDisabled":true`, "different"},
		{"hidden", `"isHidden":false,`, "", "unknown"},
		{"host", `"host":null,`, "", "unknown"},
		{"sni", "sni.example", "bearer.not-for-ui", "unknown"},
		{"address", "entry.example", "https://not-for-ui.example/token", "unknown"},
		{"host", `"host":null`, `"host":"https://not-for-ui.example/"`, "unknown"},
		{"inbound_uuid", inspectInbound, "not-for-ui", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var live liveHost
			if err := json.Unmarshal([]byte(strings.Replace(inspectSample, tc.was, tc.now, 1)), &live); err != nil {
				t.Fatal(err)
			}
			got := compareHost(expected, live, "bearer.not-for-ui")
			b, _ := json.Marshal(got)
			if strings.Contains(string(b), "not-for-ui") || got.Status != tc.status || len(got.Fields) != 8 {
				t.Fatalf("bad comparison: %s", b)
			}
			for _, f := range got.Fields {
				want := "match"
				if f.Name == tc.name {
					want = tc.status
				}
				if f.Status != want || f.Expected == nil || (f.Actual == nil) != (want == "unknown") {
					t.Errorf("bad field: %s", b)
				}
			}
		})
	}
}

func TestInspectFlowHostsPostgres(t *testing.T) {
	db := engineFixture(t, "connection_bundles connection_bundle_versions connection_bundle_nodes health_unit_status node_config_contributions core_flow_apply_operations nodes remnawave_connections flow_generated_resources")
	api := nativeengine.NewAPIPlane(db, nil)
	read := func(r *http.Request, path string, out any) int { code, _ := api.TryReadJSON(r, path, out); return code }
	service := LocalReality{Database: db}
	request := func(method, body, project, action string, want int) hostInspection {
		t.Helper()
		w := httptest.NewRecorder()
		r := fixtureRequest(method, "flow-tools/local-reality/flow/hosts", body)
		r.Header.Set("X-Axottle-Project", project)
		r.Header.Set("X-Axottle-Action", action)
		service.Panel(w, r, read)
		if w.Code != want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || strings.Contains(w.Body.String(), "not-for-ui") {
			t.Fatalf("want %d got %d: %s", want, w.Code, w.Body)
		}
		var doc hostInspection
		if want == 200 {
			if e := json.Unmarshal(w.Body.Bytes(), &doc); e != nil || doc.Project != "project" || doc.Flow != "flow" || doc.Version != "v" || doc.Number != 5 || doc.Checked.IsZero() || doc.Hosts == nil {
				t.Fatal(w.Body)
			}
		} else if w.Body.Len() > 0 && strings.Contains(w.Body.String(), "entry.example") {
			t.Fatal("unexpected response data")
		}
		return doc
	}
	check := func(want int) hostInspection { t.Helper(); return request("POST", "{}", "project", "flow-tools", want) }
	const grants = `UPDATE admins SET permissions='["connection_units.view","remnawave.view"]' WHERE id='operator'`
	fixtureSQL(t, db, grants)
	fixtureSQL(t, db, `INSERT INTO remnawave_connections(id,name,api_url,api_token_encrypted,project_id)
 VALUES('foreign','Other','https://foreign.example','wrong','other'),('rw','Live','https://live.example/api/','fixture.not-for-ui','project');
 INSERT INTO nodes(id,project_id,name,ip) VALUES ('n','project','Entry','192.0.2.1');
 INSERT INTO connection_bundles(id,project_id,name,draft_version_id,active_version_id) VALUES('flow','project','Test','draft','v');
 INSERT INTO connection_bundle_versions(id,bundle_id,version_type,version_number) VALUES('v','flow','applied',5),('draft','flow','draft',6);
 INSERT INTO flow_generated_resources(id,bundle_id,version_id,resource_type,resource_id,metadata_json) VALUES
 ('old','flow','draft','remnawave_host','draft-uuid','{"connection_id":"rw","role":"standard"}'),
 ('other','flow','v','remnawave_host','probe-uuid','{"connection_id":"rw","role":"health_probe"}')`)

	calls := 0
	result := "[" + inspectSample + "]"
	status := 200
	var during string
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	http.DefaultTransport = deliveryFixture(func(r *http.Request) (*http.Response, error) {
		calls++
		if _, ok := r.Context().Deadline(); !ok || r.Method != "GET" || r.URL.String() != "https://live.example/api/hosts" || r.Body != nil || r.Header.Get("Authorization") != "Bearer fixture.not-for-ui" {
			t.Fatal("unexpected upstream call")
		}
		if during != "" {
			fixtureSQL(t, db, during)
			during = ""
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(result)), Header: http.Header{}}, nil
	})
	request("GET", "", "project", "flow-tools", 405)
	request("POST", "{}", "project", "", 403)
	request("POST", `{"host":"n"}`, "project", "flow-tools", 400)
	request("POST", "null", "project", "flow-tools", 400)
	request("POST", "{}", "other", "flow-tools", 403)
	if got := check(200); got.Status != "unknown" || len(got.Hosts) != 0 {
		t.Fatal(got)
	}
	fixtureSQL(t, db, fmt.Sprintf(`INSERT INTO flow_generated_resources(id,bundle_id,version_id,resource_type,resource_id,metadata_json) VALUES
 ('h','flow','v','remnawave_host','%s','{"connection_id":"rw","node_id":"n","role":"standard","profile_uuid":"%s","inbound_uuid":"%s","port":443,"address":"entry.example"}'),
 ('p','flow','v','remnawave_config_profile','%s','{"connection_id":"rw","node_id":"n","role":"entry","inbound_uuid":"%s","client_sni":"sni.example","client_host":""}')`, inspectUUID, inspectProfile, inspectInbound, inspectProfile, inspectInbound))
	for _, grant := range []string{"remnawave.view", "connection_units.view"} {
		fixtureSQL(t, db, `UPDATE admins SET permissions=jsonb_build_array($1::text)`, grant)
		check(403)
	}
	fixtureSQL(t, db, grants)
	func() {
		for range cap(hostReads) {
			hostReads <- struct{}{}
			defer func() { <-hostReads }()
		}
		check(429)
	}()
	if calls != 0 {
		t.Fatal("read without valid access or bindings")
	}
	got := check(200)
	if calls != 1 || got.Status != "match" || len(got.Hosts) != 1 || got.Hosts[0].Node != "n" || got.Hosts[0].UUID != inspectUUID || len(got.Hosts[0].Fields) != 8 {
		t.Fatal(got)
	}
	result = "[" + strings.ReplaceAll(inspectSample, "ba44", "BA44") + "]"
	if got = check(200); got.Status != "match" {
		t.Fatal(got)
	}
	result = `{"response":[` + strings.Replace(inspectSample, `"host":null`, `"host":"old.example"`, 1) + `]}`
	if got = check(200); got.Status != "different" || got.Hosts[0].Fields[3].Status != "different" {
		t.Fatal(got)
	}
	result = `{"response":[]}`
	if got = check(200); got.Status != "different" || got.Hosts[0].Status != "missing" {
		t.Fatal(got)
	}
	for _, result = range []string{`null`, `{"response":null}`, `{"response":[`, `[` + inspectSample + `,` + strings.ReplaceAll(inspectSample, "ba44", "BA44") + `]`, `[]` + strings.Repeat(" ", 8<<20)} {
		check(502)
	}
	result = "[]"
	status = 206
	check(502)
	result = "not-for-ui"
	status = 500
	check(502)
	status = 200
	result = "[" + inspectSample + "]"
	during = `UPDATE admins SET permissions='["connection_units.view"]'`
	check(403)
	fixtureSQL(t, db, grants)
	during = `UPDATE remnawave_connections SET api_url='https://live.example' WHERE id='rw'`
	check(409)
	during = `UPDATE connection_bundles SET active_version_id='draft' WHERE id='flow'`
	check(409)
	fixtureSQL(t, db, `UPDATE connection_bundles SET active_version_id='v';
 UPDATE flow_generated_resources SET metadata_json=metadata_json-'client_host' WHERE id='p'`)
	if got = check(200); got.Status != "unknown" || got.Hosts[0].Fields[3].Expected != nil {
		t.Fatal(got)
	}
	before := calls
	fixtureSQL(t, db, `INSERT INTO core_flow_apply_operations(project_id,flow_id,plan_id,revision,status,draft_id,source_graph)
 VALUES('project','flow','plan','r','reconciliation_required','draft','{}')`)
	check(409)
	fixtureSQL(t, db, `DELETE FROM core_flow_apply_operations`)
	fixtureSQL(t, db, `UPDATE flow_generated_resources SET metadata_json=jsonb_set(metadata_json,'{connection_id}','"foreign"') WHERE id='h'`)
	check(409)
	fixtureSQL(t, db, `UPDATE flow_generated_resources SET metadata_json=jsonb_set(metadata_json,'{connection_id}','"rw"')-'role' WHERE id='h';
 INSERT INTO flow_generated_resources(id,bundle_id,version_id,resource_type,resource_id,metadata_json)
 SELECT 'more-'||i,'flow','v','remnawave_host',md5(i::text)::uuid::text,h.metadata_json
 FROM flow_generated_resources h,generate_series(1,64) AS i WHERE h.id='h'`)
	check(413)
	if before != calls {
		t.Fatal("unexpected upstream call for incomplete, foreign or oversize bindings")
	}
}
