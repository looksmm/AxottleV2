package nativeengine

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-sdk/availability"
	"github.com/looksmm/AxottleV2-sdk/healthpolicy"
)

func TestAvailabilityViewPeerIDs(t *testing.T) {
	p := healthpolicy.Default()
	p.Peers = true
	target := availability.Node{ID: "target", Target: availability.Target{IP: "1.1.1.1", Host: "edge.example"}}
	// A source only needs an agent. The worker does not check the source's domain.
	source := availability.Node{ID: "source", Target: availability.Target{IP: "10.0.0.1"}, Agent: "agent", Live: true, Capable: true}
	list := []availability.Node{source}
	for _, exclude := range []func(*availability.Node){
		func(n *availability.Node) { n.Paused = true },
		func(n *availability.Node) { n.Relay = &availability.RelayCheck{} },
		func(n *availability.Node) { n.Agent = "" },
		func(n *availability.Node) { n.Live = false },
		func(n *availability.Node) { n.Capable = false },
		func(n *availability.Node) { n.IP = target.IP },
		func(n *availability.Node) { n.ID = target.ID },
	} {
		n := source
		n.ID = "exclude"
		exclude(&n)
		list = append(list, n)
	}
	if ids := availabilityPeerIDs(target, list, p, false); !slices.Equal(ids, []string{"source"}) {
		t.Fatal(ids)
	}
	empty := func(n availability.Node, policy healthpolicy.Policy, independent bool) {
		t.Helper()
		if ids := availabilityPeerIDs(n, list, policy, independent); ids == nil || len(ids) != 0 {
			t.Fatalf("want empty array, got %#v", ids)
		}
	}
	empty(target, p, true)
	empty(target, healthpolicy.Default(), false)
	n := target
	n.Paused = true
	empty(n, p, false)
	n = target
	n.Relay = &availability.RelayCheck{Port: 443, SNI: "relay.example", Generation: 1}
	empty(n, p, false)
	n = target
	n.IP = "10.0.0.2"
	empty(n, p, false)
	p.Scheduler = false
	empty(target, p, false)
}

func TestAvailabilityViewFreshness(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	p := healthpolicy.Default()
	p.Front, p.Peers = true, true
	bad := availability.Reading{Sample: availability.Sample{Code: "tcp"}, At: now.Unix() - 10, Total: 1, Alarm: true}
	expired, future := bad, bad
	expired.At -= 900
	future.At = now.Unix() + 61
	n := availability.Node{ID: "target", Updated: now, Target: availability.Target{IP: "1.1.1.1", Host: "edge.example"},
		State: availability.State{Sources: map[string]availability.Reading{
			"core": bad, "xray": expired, "peer": future, "retired": bad,
		}}}
	peers := map[string]string{"peer": "Peer"}
	item := availabilityView(n, p, now, peers, false, true)
	r := item["sources"].(map[string]availability.Reading)
	if len(r) != 3 || !r["xray"].Stale || !r["peer"].Stale || item["signal"].(availability.Signal).Status != "incident" ||
		!slices.Equal(item["incident_sources"].([]string), []string{"core"}) {
		t.Fatal(item)
	}
	if len(n.State.Sources) != 4 || n.State.Sources["xray"].Stale {
		t.Fatal("reading the view changed stored state")
	}
	recovery := bad
	recovery.OK, recovery.Passed, recovery.Code = 1, 1, "ok"
	n.State.Sources["core"] = recovery
	item = availabilityView(n, p, now, peers, false, false)
	if !slices.Equal(item["recovering_sources"].([]string), []string{"core"}) || !item["expires_at"].(time.Time).After(now) {
		t.Fatal(item)
	}
	for _, age := range []time.Duration{4 * time.Minute, -2 * time.Minute, 0} {
		n.Updated = now.Add(-age)
		n.Paused = age == 0
		item = availabilityView(n, p, now, peers, false, false)
		if item["stale"] != true || item["signal"].(availability.Signal).Status != "unknown" ||
			len(item["incident_sources"].([]string)) != 0 || item["sources"] != nil || item["expires_at"] != nil {
			t.Fatal(item)
		}
	}
}

func TestAvailabilityViewIndependentSnapshot(t *testing.T) {
	now := time.Now().UTC()
	p := healthpolicy.Default()
	old := availability.Reading{Sample: availability.Sample{Code: "tunnel"}, At: now.Unix() - 240, Total: 1, Alarm: true}
	n := availability.Node{ID: "stub", Updated: now, State: availability.State{
		Sources: map[string]availability.Reading{"xray": old},
	}}
	item := availabilityView(n, p, now, nil, true, true)
	if !item["sources"].(map[string]availability.Reading)["xray"].Stale ||
		item["signal"].(availability.Signal).Status != "unknown" || len(item["incident_sources"].([]string)) != 0 {
		t.Fatal(item)
	}
}

func TestAvailabilityViewLegacyFailure(t *testing.T) {
	now := time.Now().UTC()
	sample := availability.Reading{Sample: availability.Sample{Code: "failed"}, At: now.Unix(), Total: 1}
	n := availability.Node{ID: "legacy", Updated: now, State: availability.State{
		Sources: map[string]availability.Reading{"xray": sample},
	}}
	for _, independent := range []bool{false, true} {
		item := availabilityView(n, healthpolicy.Default(), now, nil, independent, true)
		if item["signal"].(availability.Signal).Status != "pending" || len(item["incident_sources"].([]string)) != 0 ||
			item["sources"].(map[string]availability.Reading)["xray"].Failed != 0 {
			t.Fatal(item)
		}
	}
}

func TestAvailabilityViewRelay(t *testing.T) {
	p := healthpolicy.Default()
	p.Front = true
	now := time.Now().UTC()
	relay := &availability.RelayCheck{Port: 8443, SNI: "private-backend.example", Generation: 12345}
	n := availability.Node{ID: "bridge", Updated: now, Target: availability.Target{IP: "1.1.1.1"}, Relay: relay,
		State: availability.State{Relay: relay, Sources: map[string]availability.Reading{
			"core": {Sample: availability.Sample{Code: "ok"}, At: now.Unix(), OK: 1, Total: 1},
		}}}
	item := availabilityView(n, p, now, nil, false, false)
	b, err := json.Marshal(item)
	if err != nil || strings.Contains(string(b), relay.SNI) || !strings.Contains(string(b), `"relay":{"port":8443}`) ||
		item["signal"].(availability.Signal).Status != "ok" {
		t.Fatal(string(b), err)
	}
	n.Relay = &availability.RelayCheck{}
	item = availabilityView(n, p, now, nil, false, true)
	if item["supported"] != false || len(item["relay"].(map[string]int)) != 0 || item["signal"].(availability.Signal).Status != "unknown" {
		t.Fatal(item)
	}
}

type availabilityViewReport struct {
	Project string
	Names   map[string]string
	Nodes   []struct {
		ID      string
		Mode    string `json:"management_mode"`
		Relay   map[string]int
		Updated *time.Time `json:"updated_at"`
		Peers   []string   `json:"peer_ids"`
		Alarms  []string   `json:"incident_sources"`
		Signal  availability.Signal
		Sources map[string]availability.Reading
		History []availability.Event
		Daily   []availability.Bucket
		Paused  bool
		Stale   bool
	}
}

func TestAvailabilityViewPostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	f.exec(`UPDATE admins SET permissions='["nodes.view","health.view"]';
		CREATE TABLE core_tcp_relays(node_id text,target_id text,port int,server_name text,updated_at timestamptz,target_ip text,listen_ip text,state text);
		CREATE TABLE axottle_path_history (LIKE public.axottle_path_history INCLUDING ALL);
		INSERT INTO system_settings(key,value_json) VALUES('health.settings','{"https_enabled":true,"peer_checks_enabled":true}');
		UPDATE nodes SET ip='1.1.1.1',domain='edge.example' WHERE id='n';
		INSERT INTO nodes(id,project_id,name,ip,status,management_mode) VALUES
			('peer','p','Peer','10.0.0.1','active','axottle_managed'),
			('pause','p','Pause','10.0.0.2','active','axottle_managed');
		INSERT INTO agents(id,node_id,auth_token_hash,status,capabilities_json,last_heartbeat_at)
			SELECT id,id,id,'online','{"can_check_availability":true}',now() FROM nodes WHERE id IN ('peer','pause');
		INSERT INTO node_suppressions(id,node_id,suppress_health) VALUES('s1','pause',true);
		INSERT INTO axottle_path_history SELECT 'p','n','xray',extract(epoch from now())::bigint,
			jsonb_build_object('code','tunnel','at',extract(epoch from now())::bigint,'total',1,'ok',0,'alarm',true);
		INSERT INTO system_settings(key,value_json) SELECT 'availability.v1.n',jsonb_build_object(
			'project','p','agent','a','ip','1.1.1.1','host','edge.example',
			'sources',jsonb_build_object('xray',reading,'pause',reading,'other',reading))
			FROM axottle_path_history;
		INSERT INTO axottle_path_history SELECT 'q','n','xray',ts,reading FROM axottle_path_history;`)
	get := func(pid, id string, want int) availabilityViewReport {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/health/availability?node_id="+id, nil)
		req.Header.Set(nativeSessionHeader, "mode-session")
		req.Header.Set("X-Axottle-Project", pid)
		w := httptest.NewRecorder()
		if !f.Handle(w, req) || w.Code != want {
			t.Fatal(id, w.Code, w.Body.String())
		}
		var report availabilityViewReport
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil || report.Project != pid || report.Names["other"] != "" ||
				(id != "" && (len(report.Nodes) != 1 || report.Nodes[0].ID != id)) {
				t.Fatal(err, w.Body.String())
			}
		}
		return report
	}
	get("q", "other", 403)
	get("p", "other", 404)
	n := get("p", "n", 200).Nodes[0]
	if n.Mode != "axottle_managed" || !slices.Equal(n.Peers, []string{"peer"}) || len(n.Sources) != 1 || n.Updated == nil {
		t.Fatal(n)
	}
	items := []map[string]any{{"id": "n", "management_mode": n.Mode}}
	f.directoryAvailability(t.Context(), "p", &Operator{Permissions: []string{"nodes.view"}}, items)
	if items[0]["availability"] != nil {
		t.Fatal("summary without permission", items)
	}
	f.directoryAvailability(t.Context(), "p", &Operator{Permissions: []string{"nodes.view", "health.view"}}, items)
	if a, ok := items[0]["availability"].(map[string]any); !ok || a["status"] != "incident" || a["expires_at"] == nil {
		t.Fatal(items)
	}
	f.exec(`UPDATE nodes SET management_mode='agentless',node_type='relay' WHERE id='n';
		UPDATE system_settings SET value_json=jsonb_set(value_json,'{sources,core}',value_json#>'{sources,xray}') WHERE key='availability.v1.n';
		INSERT INTO axottle_path_history SELECT 'p','n','core',ts,reading||'{"revision":"relay:12"}'
			FROM axottle_path_history WHERE project_id='p';
		INSERT INTO axottle_path_history SELECT 'p','n','a'||i,ts,reading
			FROM axottle_path_history,generate_series(1,400) i WHERE source='xray' AND project_id='p'`)
	if summary := get("p", "", 200); len(summary.Nodes) != 2 || summary.Names["n"] != "" {
		t.Fatal(summary)
	}
	n = get("p", "n", 200).Nodes[0]
	if n.Mode != "agentless" || n.Peers == nil || len(n.Peers) != 0 || n.Relay != nil || n.Stale ||
		n.Signal.Status != "incident" || !slices.Equal(n.Alarms, []string{"xray"}) || len(n.Sources) != 1 ||
		len(n.History) != 1 || n.History[0].Source != "xray" || len(n.Daily) != 1 || n.Daily[0].Source != "xray" || n.Daily[0].Total != 1 {
		t.Fatal(n)
	}
	f.exec(`INSERT INTO node_suppressions(id,node_id,suppress_health) VALUES('s2','n',true)`)
	n = get("p", "n", 200).Nodes[0]
	if !n.Paused || !n.Stale || n.Signal.Status != "unknown" || len(n.Alarms) != 0 || len(n.History) != 1 {
		t.Fatal(n)
	}
	f.exec(`UPDATE node_suppressions SET revoked_at=now() WHERE node_id='n';
		UPDATE system_settings SET value_json=jsonb_set(value_json,'{project}','"q"') WHERE key='availability.v1.n'`)
	n = get("p", "n", 200).Nodes[0]
	if n.Paused || n.Updated != nil || len(n.Sources) != 0 || n.Signal.Status != "unknown" || len(n.History) != 1 {
		t.Fatal(n)
	}
	f.check("SELECT count(*)=4 AND count(*) FILTER (WHERE status='pending')=2 FROM agent_tasks")
	f.exec(`UPDATE admins SET permissions='["nodes.view"]'`)
	get("p", "n", 403)
}

func TestAvailabilityListCounts(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	p := healthpolicy.Default()
	p.Front, p.Peers = true, true
	good := availability.Reading{Sample: availability.Sample{Code: "ok", HTTP: 403}, At: now.Unix(), OK: 1, Total: 1}
	old, passing, inconsistent := good, good, good
	passing.At -= availability.SourceTTL("peer", p)
	passing.Passed, passing.Alarm = 1, true
	old.At = passing.At - 1
	inconsistent.HTTP = 503
	n := availability.Node{ID: "target", Updated: now, Target: availability.Target{IP: "1.1.1.1", Host: "test.example"},
		State: availability.State{Sources: map[string]availability.Reading{
			"core": good, "peer": passing, "stale": old, "retired": good, "missing": {}, "inconsistent": inconsistent,
			"bad":  {Sample: availability.Sample{Code: "tcp"}, At: now.Unix(), Total: 1, Alarm: true},
			"xray": {Sample: availability.Sample{Code: "tunnel"}, At: now.Unix(), Total: 24, OK: 23, Alarm: true},
		}}}
	peers := map[string]string{"peer": "A", "stale": "B", "missing": "C", "bad": "D", "inconsistent": "E"}
	get := func(at time.Time) map[string]any { return availabilityView(n, p, at, peers, false, false) }
	item := get(now)
	want := pathCounts{Core: pathCount{1, 1}, Peers: pathCount{1, 2}, Xray: pathCount{23, 24}, Expires: now.Add(time.Second)}
	if item["path_counts"] != want || item["sources"] != nil || !slices.Equal(item["recovering_sources"].([]string), []string{"peer"}) {
		t.Fatal(item)
	}
	next := get(now.Add(time.Second))
	if c := next["path_counts"].(pathCounts); c.Peers != (pathCount{0, 1}) || !c.Expires.Equal(now.Add(3*time.Minute)) || !slices.Equal(next["incident_sources"].([]string), []string{"bad", "xray"}) {
		t.Fatal(next)
	}
	p.Front, p.Peers = false, false
	if c := get(now)["path_counts"].(pathCounts); c.Core.Total+c.Peers.Total != 0 || c.Xray.Total != 24 {
		t.Fatal(c)
	}
	if get(now.Add(181 * time.Second))["path_counts"] != nil || availabilityView(n, p, now, peers, false, true)["path_counts"] != nil {
		t.Fatal("unexpected list counts")
	}
	n.Paused = true
	if get(now)["path_counts"] != nil {
		t.Fatal("paused target")
	}
}

func TestPartialRoutes(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	p := healthpolicy.Default()
	p.Front, p.Peers = true, true
	good := availability.Reading{Sample: availability.Sample{Code: "ok", HTTP: 403}, OK: 1, Total: 1, At: now.Unix()}
	bad := availability.Reading{Sample: availability.Sample{Code: "tcp"}, Total: 1, At: now.Unix(), Alarm: true}
	recovering, pending, last := good, bad, good
	recovering.Alarm, recovering.Passed = true, 1
	pending.Alarm, pending.Failed = false, 1
	last.At -= availability.SourceTTL("core", p)
	peers := map[string]string{"a": "A", "b": "B", "c": "C"}
	view := func(at time.Time, sources map[string]availability.Reading, detail bool) map[string]any {
		n := availability.Node{ID: "n", Updated: now, Target: availability.Target{IP: "1.1.1.1", Host: "test.example"}, State: availability.State{Sources: sources}}
		return availabilityView(n, p, at, peers, false, detail)
	}
	sources := map[string]availability.Reading{"core": last, "a": bad, "b": recovering, "c": pending}
	for _, detail := range []bool{false, true} {
		got := view(now, sources, detail)
		if got["signal"].(availability.Signal).Status != "partial" || !slices.Equal(got["partial_sources"].([]string), []string{"a", "b", "c"}) ||
			len(got["incident_sources"].([]string)) != 0 || len(got["recovering_sources"].([]string)) != 0 || !got["expires_at"].(time.Time).Equal(now.Add(time.Second)) {
			t.Fatal(got)
		}
		if detail && !got["sources"].(map[string]availability.Reading)["a"].Alarm {
			t.Fatal("lost diagnostic")
		}
		if got = view(now.Add(time.Second), sources, detail); got["signal"].(availability.Signal).Status != "incident" || got["partial_sources"] != nil {
			t.Fatal(got)
		}
	}
	if got := view(now, map[string]availability.Reading{"a": pending, "b": good}, false); got["signal"].(availability.Signal).Status != "partial" {
		t.Fatal(got)
	}
	broken, wrong, cert, dns, absent := good, good, bad, bad, good
	absent.HTTP = 0
	broken.HTTP, wrong.Code, cert.Code, dns.Code = 503, "unknown", "certificate", "dns_mismatch"
	for _, v := range []map[string]availability.Reading{
		{"a": bad}, {"a": bad, "xray": good}, {"a": bad, "core": bad, "b": good}, {"a": bad, "xray": pending, "core": good},
		{"a": bad, "core": absent}, {"a": bad, "core": broken}, {"a": bad, "b": wrong}, {"a": cert, "core": good}, {"a": dns, "core": good}, {"a": bad, "b": recovering},
	} {
		if got := view(now, v, false); got["signal"].(availability.Signal).Status != "incident" || got["partial_sources"] != nil {
			t.Fatal(got)
		}
	}
}
