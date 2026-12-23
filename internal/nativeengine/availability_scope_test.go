package nativeengine

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-sdk/availability"
	"github.com/looksmm/AxottleV2-sdk/healthpolicy"
)

func TestAvailabilityScopePostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	f.exec(`UPDATE admins SET permissions='["nodes.view","health.view"]';
  CREATE TABLE core_tcp_relays (LIKE public.core_tcp_relays INCLUDING ALL);
  CREATE TABLE axottle_path_history (LIKE public.axottle_path_history INCLUDING ALL);
  INSERT INTO system_settings(key,value_json) VALUES('health.settings','{"https_enabled":true,"peer_checks_enabled":true}');
  UPDATE nodes SET ip='4.4.4.4',domain='edge.example' WHERE id='n';
  INSERT INTO nodes(id,project_id,name,ip,status,management_mode,country_code) VALUES
  ('fi','p','Finland','1.1.1.1','active','axottle_managed','FI'),
  ('ru','p','Russia','8.8.8.8','active','axottle_managed','RU');
  INSERT INTO axottle_path_history SELECT 'p','n','fi',ts,jsonb_build_object('code','tcp','at',ts,'ok',0,'total',1,'alarm',true)
  FROM (SELECT floor(extract(epoch FROM now()))::bigint ts) sample;
  INSERT INTO system_settings(key,value_json)
  SELECT 'availability.v1.n',jsonb_build_object('project','p','agent','a','ip','4.4.4.4','host','edge.example',
    'sources',jsonb_build_object('fi',reading,'ru',jsonb_build_object('code','ok','at',ts,'http',204,'ok',1,'total',1)))
  FROM axottle_path_history;`)
	report := func(want string) {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/v1/health/availability?node_id=n", nil)
		r.Header.Set(nativeSessionHeader, "mode-session")
		r.Header.Set("X-Axottle-Project", "p")
		w := httptest.NewRecorder()
		var v availabilityViewReport
		if !f.Handle(w, r) || w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || len(v.Nodes) != 1 {
			t.Fatal(w.Code, w.Body.String())
		}
		n := v.Nodes[0]
		if n.Signal.Status != want || n.Signal.StatisticsOnly("fi") != (want == "ok") ||
			!n.Sources["fi"].Alarm || len(n.History) != 1 || n.History[0].Source != "fi" {
			t.Fatal(want, n)
		}
	}
	report("partial")
	call := func(method, path, body string, want int) availabilityScopeView {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/health/availability-scope"+path, strings.NewReader(body))
		r.Header.Set(nativeSessionHeader, "mode-session")
		r.Header.Set("X-Axottle-Project", "p")
		w := httptest.NewRecorder()
		if !f.Handle(w, r) || w.Code != want {
			t.Fatalf("got %d want %d %s", w.Code, want, w.Body.String())
		}
		var view availabilityScopeView
		if want == 200 && json.Unmarshal(w.Body.Bytes(), &view) != nil {
			t.Fatal(w.Body.String())
		}
		return view
	}
	const body = `{"project":"p","node_id":"n","revision":0,"policy":{"mode":"selected","countries":["RU"],"overrides":{"fi":"statistics"}}}`
	if v := call("GET", "?node_id=n", "", 200); v.Manage || v.Revision != 0 || len(v.Peers) != 2 || v.Policy.Mode != "all" {
		t.Fatal(v)
	}
	call("GET", "?node_id=other", "", 404)
	call("GET", "?node_id=n&node_id=fi", "", 400)
	call("POST", "", body, 403)
	f.exec(`UPDATE admins SET permissions='["nodes.view","health.view","health.manage"]'`)
	for _, from := range []string{"n", "other", "core", "xray", "missing"} {
		call("POST", "", strings.Replace(body, `"fi"`, `"`+from+`"`, 1), 400)
	}
	call("POST", "", strings.Replace(body, `"RU"`, `"NL"`, 1), 400)
	call("POST", "", strings.Replace(body, `"project":"p"`, `"project":"q"`, 1), 400)
	call("POST", "", strings.Replace(body, `"revision":0`, `"revision":null`, 1), 400)
	call("POST", "", strings.Replace(body, `"mode"`, `"disable_xray":true,"mode"`, 1), 400)
	saved := call("POST", "", body, 200)
	report("ok")
	if saved.Revision != 1 || !saved.Manage || !saved.Policy.StatisticsOnly("fi", "FI") {
		t.Fatal(saved)
	}
	call("POST", "", body, 409)
	v := call("GET", "?node_id=n", "", 200)
	if v.Revision != 1 || v.Policy.Mode != "selected" || v.Policy.Overrides["fi"] != "statistics" {
		t.Fatal(v)
	}
	f.check(`SELECT count(*)=1 FROM audit_log WHERE actor_id='alice' AND action='health.availability_scope.update' AND metadata_json->>'project_id'='p'`)
	call("POST", "", `{"project":"p","node_id":"n","revision":1,"policy":{"mode":"all","countries":[],"overrides":{}}}`, 200)
	if v = call("GET", "?node_id=n", "", 200); v.Policy.StatisticsOnly("fi", "FI") || v.Revision != 2 {
		t.Fatal(v)
	}
	report("partial")
}

func TestAvailabilityScopeListAndDetail(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	p := healthpolicy.Default()
	p.Peers, p.Front = true, true
	good := availability.Reading{Sample: availability.Sample{Code: "ok", HTTP: 204}, At: now.Unix(), OK: 1, Total: 1}
	fail := availability.Reading{Sample: availability.Sample{Code: "tcp"}, At: now.Unix(), Alarm: true, Total: 1}
	n := availability.Node{ID: "edge", Updated: now, Target: availability.Target{IP: "1.1.1.1", Host: "edge.example.org"},
		State: availability.State{Sources: map[string]availability.Reading{"fi": fail, "ru": good, "core": good}}}
	peers := map[string]string{"fi": "Finland", "ru": "Russia"}
	n.State.ConfigurePeers(availability.PeerPolicy{Mode: "selected", Countries: []string{"RU"}}, map[string]string{"fi": "FI", "ru": "RU"})
	view := func(detail bool) map[string]any { return availabilityView(n, p, now, peers, false, detail) }
	list, detail := view(false), view(true)
	sig := list["signal"].(availability.Signal)
	if sig.Status != "ok" || sig.Statistics == nil || sig.Statistics.Total != 1 || len(sig.Statistics.Sources) != 0 || list["path_counts"].(pathCounts).Peers != (pathCount{1, 1}) {
		t.Fatal(list)
	}
	if detail["signal"].(availability.Signal).Status != "ok" || !detail["signal"].(availability.Signal).StatisticsOnly("fi") || !detail["sources"].(map[string]availability.Reading)["fi"].Alarm || len(detail["incident_sources"].([]string)) > 0 || detail["partial_sources"] != nil {
		t.Fatal(detail)
	}
	last := fail
	last.At -= availability.SourceTTL("fi", p)
	n.State.Sources["fi"] = last
	if v := view(false); !v["path_counts"].(pathCounts).Expires.Equal(now.Add(time.Second)) || !v["expires_at"].(time.Time).Equal(now.Add(3*time.Minute)) {
		t.Fatal("optional measurement expired the health verdict", v)
	}
	delete(n.State.Sources, "core")
	n.State.Sources["fi"] = good
	n.State.Sources["ru"] = fail
	if v := view(true); v["signal"].(availability.Signal).Status != "incident" {
		t.Fatal("optional success downgraded a real outage", v)
	}
}
