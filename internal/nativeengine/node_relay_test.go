package nativeengine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/flowstore"
	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
	"github.com/looksmm/AxottleV2-sdk/tcprelay"
)

func TestRelayInstallIsolation(t *testing.T) {
	q := setupRequest{setupSSH: setupSSH{IP: "1.2.3.4", Port: 22}, Name: "Relay-1", Mode: "relay", DNS: "manual", Cert: "none", Conn: "c", RelayTarget: "bridge", RelayLimit: 256, NodePort: 443}
	if !q.normalize() || !q.valid() {
		t.Fatal("valid relay rejected")
	}
	q.RelayBackend = tcprelay.Nginx
	if !q.valid() {
		t.Fatal("nginx rejected")
	}
	j := setupJob{q: q}
	if j.deferred() {
		t.Fatal("treated as standby")
	}
	var kinds []string
	for _, s := range j.steps() {
		kinds = append(kinds, s.kind)
	}
	if strings.Join(kinds, ",") != "agent.dependencies,agent.ssh_install,agent.await_heartbeat,relay.apply" {
		t.Fatal(kinds)
	}
	for _, change := range []func(*setupRequest){
		func(v *setupRequest) { v.RelayBackend = "unknown" }, func(v *setupRequest) { v.Primary = true }, func(v *setupRequest) { v.NodePort = v.Port }, func(v *setupRequest) { v.Mode = "create_new"; v.Primary = true },
		func(v *setupRequest) { v.UFW = true }, func(v *setupRequest) { v.Profile = "external" }, func(v *setupRequest) { v.RelayLimit = 65535 },
	} {
		other := q
		change(&other)
		if other.valid() {
			t.Fatal("mixed mode or unsafe input accepted")
		}
	}
}

func TestRelaySettingsPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("node_config_contributions connection_bundles flow_graphs flow_blocks flow_generated_resources") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(tcprelaystore.Schema)
	exec(`CREATE TABLE core_flow_apply_operations(project_id text, status text);
 UPDATE nodes SET node_type='relay',runtime_mode='systemd_relay',ip='1.2.3.4',connection_id='c',node_port=8443 WHERE id='n';
 INSERT INTO nodes(id,project_id,ip,name,domain,management_mode,status,connection_id,remnawave_node_id) VALUES('bridge','p','5.6.7.8','RU-test','bridge.example.org','axottle_managed','active','c','remote');
 INSERT INTO connection_bundles(id,project_id,name,status,work_state,active_version_id,draft_version_id)VALUES('flow','p','flow','applied','applied','v','draft');
 INSERT INTO flow_graphs(id,bundle_id,version_id) VALUES('g','flow','draft');
 INSERT INTO flow_blocks(id,bundle_id,graph_id,type,data_json) VALUES('b','flow','g','entry_node','{"assigned_node_ids":["bridge"]}');
 INSERT INTO node_config_contributions(id,node_id,bundle_id,version_id,profile_role,status,body_fragment_json) VALUES('contrib','bridge','flow','v','entry','active','{"inbounds":[{"port":443,"protocol":"vless","streamSettings":{"network":"xhttp","security":"reality","realitySettings":{"serverNames":["bridge.example.org"]}}}]}');
 INSERT INTO core_tcp_relays VALUES('n','bridge','1.2.3.4',8443,'5.6.7.8','bridge.example.org',256,'verified',now());`)
	ctx := t.Context()
	if _, err := resolveRelay(ctx, db, "p", "c", "1.2.3.4", 8443, 256, "bridge", 443); err != tcprelay.ErrBinding {
		t.Fatalf("entry without a live agent accepted: %v", err)
	}
	exec(`INSERT INTO agents(id,node_id,auth_token_hash,status,last_heartbeat_at)
 VALUES('bridge-a','bridge','bridge-hash','online',now()-interval '15 minutes')`)
	if pairs, err := tcprelaystore.Available(ctx, db, "p"); err != nil || len(pairs) != 0 {
		t.Fatalf("stale bridge still offered: %v %v", pairs, err)
	}
	exec(`UPDATE agents SET last_heartbeat_at=now() WHERE node_id='bridge'`)
	cfg, err := resolveRelay(ctx, db, "p", "c", "1.2.3.4", 8443, 256, "bridge", 443)
	if err != nil || !cfg.Valid() {
		t.Fatal(cfg, err)
	}
	if _, err = resolveRelay(ctx, db, "p", "c", "1.2.3.4", 8443, 256, "bridge", 9443); err != tcprelay.ErrBinding {
		t.Fatal("unreviewed port", err)
	}
	exec("UPDATE node_config_contributions SET body_fragment_json=jsonb_set(body_fragment_json,'{inbounds,0,port}','9443')")
	if c, err := resolveRelay(ctx, db, "p", "c", "1.2.3.4", 8443, 256, "bridge", 9443); err != nil || c.TargetPort != 9443 {
		t.Fatal(c, err)
	}
	if pairs, err := tcprelaystore.Available(ctx, db, "p"); err != nil || len(pairs) != 0 {
		t.Fatal("stale port", pairs, err)
	}
	exec("UPDATE node_config_contributions SET body_fragment_json=jsonb_set(body_fragment_json,'{inbounds,0,port}','443')")
	for _, scope := range [][2]string{{"other", "c"}, {"p", "other"}} {
		if _, err = resolveRelay(ctx, db, scope[0], scope[1], "1.2.3.4", 8443, 256, "bridge", 443); err == nil {
			t.Fatal("cross-scope relay permitted")
		}
	}
	update := func(body string, can bool, code int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("PUT", "/configurator", strings.NewReader(body))
		flowstore.Serve(w, r, db, "p", "flow", can)
		if w.Code != code {
			t.Fatalf("%d: %s", w.Code, w.Body.String())
		}
		var data map[string]any
		if e := json.Unmarshal(w.Body.Bytes(), &data); e != nil {
			t.Fatal(e)
		}
		return data
	}
	const valid = `{"tcp_relays":{"bridge":"n"}}`
	update(valid, false, 403)
	update(`{"tcp_relays":{"bridge":"missing"}}`, true, 409)
	const add = `{"relay_edit":{"target_id":"bridge","expected_id":"","relay_id":"n","backend":"systemd"}}`
	const remove = `{"relay_edit":{"target_id":"bridge","expected_id":"n","remove":true}}`
	update(add, false, 403)
	for _, payload := range []string{add, remove, valid, `{"tcp_relays":{}}`, `{"tcp_relays":null,"fingerprint":"ios"}`} {
		update(payload, true, 409)
	}
	if err := flowstore.Ensure(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO axottle_flow_configurator(bundle_id,mode,tcp_relays) VALUES('flow','inject_hosts','{"bridge":"n"}')`)
	d := update(`{"fingerprint":"firefox"}`, true, 200)
	if d["tcp_relays"] != nil || d["relay_options"] != nil {
		t.Fatal("relay options leaked into settings")
	}
	if cfg, _, e := flowstore.Load(ctx, db, "flow"); e != nil || cfg.Relays != `{"bridge":"n"}` {
		t.Fatal("unrelated edit lost legacy binding", e)
	}
	var dirty bool
	if err = db.QueryRow(`SELECT work_state='dirty' FROM connection_bundles WHERE id='flow'`).Scan(&dirty); err != nil || !dirty {
		t.Fatal(err)
	}
	exec(`INSERT INTO flow_generated_resources(id,bundle_id,version_id,resource_type,resource_id,metadata_json)VALUES('res','flow','v','remnawave_config_profile','prof','{"tcp_relay_id":"n"}')`)
	j := setupJob{api: &APIPlane{db: db}, project: "p", node: "n"}
	if err = j.changeRelay(ctx, "relay-remove"); err == nil || !strings.Contains(err.Error(), "связанные Flow") {
		t.Fatalf("missing delete guard: %v", err)
	}
	// The running Flow must keep its endpoint and client revision when
	// switching backends. Simulate an agent with a deterministic proof.
	exec(`CREATE FUNCTION relay_proof() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
  NEW.status:='succeeded';
  NEW.result_json:=jsonb_build_object('verified',true,'backend',coalesce(NEW.payload_json->>'backend','systemd'));
  NEW.finished_at:=now();
  RETURN NEW;
 END; $$;
 CREATE TRIGGER proof BEFORE INSERT ON agent_tasks FOR EACH ROW EXECUTE FUNCTION relay_proof();`)
	j.api.install = &nodeInstaller{verifyRelay: func(_ context.Context, c tcprelay.Config) error {
		if c.TargetIP != "5.6.7.8" || c.Port != 8443 || c.Limit != 256 {
			t.Fatal("endpoint modified")
		}
		if c.Backend == tcprelay.Nginx {
			return errors.New("injected external failure")
		}
		return nil
	}}
	j.q.RelayBackend = tcprelay.Nginx
	if e := j.changeRelay(ctx, "relay-switch"); e == nil || !strings.Contains(e.Error(), "Прежняя служба восстановлена") {
		t.Fatalf("rollback: %v", e)
	}
	check := func(want tcprelay.Backend) {
		t.Helper()
		choices, e := tcprelaystore.Available(ctx, db, "p")
		if e != nil || len(choices) != 1 || choices[0].Backend != want {
			t.Fatalf("bad backend: %+v %v", choices, e)
		}
		resolved, e := tcprelaystore.Resolve(ctx, db, "p", map[string]string{"bridge": "n"})
		if e != nil || resolved["bridge"].Config != cfg {
			t.Fatalf("user binding changed: %+v %v", resolved, e)
		}
	}
	check(tcprelay.Systemd)
	j.api.install.verifyRelay = func(context.Context, tcprelay.Config) error { return nil }
	if e := j.changeRelay(ctx, "relay-switch"); e != nil {
		t.Fatal(e)
	}
	check(tcprelay.Nginx)
	if e := j.changeRelay(ctx, "relay-switch"); e == nil {
		t.Fatal("accepted duplicate switch")
	}
	j.q.RelayBackend = tcprelay.Systemd
	if e := j.changeRelay(ctx, "relay-switch"); e != nil {
		t.Fatal(e)
	}
	check(tcprelay.Systemd)
	exec("UPDATE nodes SET ip='5.6.7.9' WHERE id='bridge'")
	update(valid, true, 409)
	exec(`UPDATE axottle_flow_configurator SET tcp_relays='{"bridge":"n","other":"offline"}' WHERE bundle_id='flow'`)
	update(remove, true, 409)
	loaded, _, err := flowstore.Load(ctx, db, "flow")
	if err != nil || loaded.Relays != `{"bridge":"n","other":"offline"}` || loaded.Fingerprint != "firefox" {
		t.Fatal("legacy request changed settings", err)
	}
}

func TestRelaySitePostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("node_domains node_config_contributions connection_bundles") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(tcprelaystore.Schema)
	exec(`UPDATE nodes SET node_type='relay',runtime_mode='systemd_relay',ip='1.2.3.4',domain='site.example.org',connection_id='c',node_port=443 WHERE id='n';
 INSERT INTO nodes(id,project_id,ip,name,domain,management_mode,status,connection_id,remnawave_node_id) VALUES('bridge','p','5.6.7.8','RU-test','bridge.example.org','axottle_managed','active','c','remote');
 INSERT INTO agents(id,node_id,auth_token_hash,status,last_heartbeat_at) VALUES('bridge-a','bridge','auth-bridge','online',now());
 INSERT INTO connection_bundles(id,project_id,name,status,work_state,active_version_id,draft_version_id)VALUES('flow','p','flow','applied','applied','v','draft');
 INSERT INTO node_config_contributions(id,node_id,bundle_id,version_id,profile_role,status,body_fragment_json) VALUES('contrib','bridge','flow','v','entry','active','{"inbounds":[{"port":443,"protocol":"vless","streamSettings":{"network":"xhttp","security":"reality","realitySettings":{"serverNames":["bridge.example.org"]}}}]}');
 INSERT INTO core_tcp_relays VALUES('n','bridge','1.2.3.4',443,'5.6.7.8','bridge.example.org',256,'verified',now(),'nginx');
 CREATE FUNCTION page_proof() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
  NEW.status:='succeeded';
  NEW.result_json:=jsonb_build_object('verified',true,'backend','nginx','site_enabled',NEW.payload_json ? 'site','site_ok',true);
  NEW.finished_at:=now();
  RETURN NEW;
 END; $$;
 CREATE TRIGGER proof BEFORE INSERT ON agent_tasks FOR EACH ROW EXECUTE FUNCTION page_proof();`)
	ctx := t.Context()
	api := &APIPlane{db: db, install: &nodeInstaller{
		verifyRelay: func(context.Context, tcprelay.Config) error { return nil },
		verifySite:  func(context.Context, tcprelay.Config) error { return nil },
		lookup:      func(context.Context, string) ([]string, error) { return []string{"1.2.3.4"}, nil },
	}}
	s := tcprelay.Site{Domain: "site.example.org", Template: "inkdown", Unknown: "reject"}
	q := &relaySiteRequest{Enabled: true, Site: &s}
	j := setupJob{api: api, project: "p", node: "n", op: &Operator{}, relayPage: q}
	read := func(want string) {
		var template string
		var pending bool
		if e := db.QueryRow("SELECT updated_at,coalesce(site->>'template',''),site_pending IS NOT NULL FROM core_tcp_relays WHERE node_id='n'").Scan(&q.Expected, &template, &pending); e != nil || template != want || pending {
			t.Fatal(e, template, pending)
		}
	}
	read("")
	old := q.Expected.Add(-1)
	j.relayExpected = &old
	for _, op := range []string{"relay-switch", "relay-remove", "relay-verify", "relay-site"} {
		if err := j.changeRelay(ctx, op); err == nil || !strings.Contains(err.Error(), "Другой оператор") {
			t.Fatalf("stale %s: %v", op, err)
		}
	}
	j.relayExpected = nil
	if e := j.changeRelay(ctx, "relay-site"); e == nil {
		t.Fatal("missing permission")
	}
	j.op.Permissions = []string{"selfsteal.manage"}
	s.Domain = "other.example.org"
	if e := j.changeRelay(ctx, "relay-site"); e == nil {
		t.Fatal("unbound domain accepted")
	}
	s.Domain = "site.example.org"
	if e := j.changeRelay(ctx, "relay-site"); e != nil {
		t.Fatal(e)
	}
	if e := j.changeRelay(ctx, "relay-site"); e == nil {
		t.Fatal("stale revision accepted")
	}
	read("inkdown")
	j.op.Permissions = append(j.op.Permissions, "nodes.edit")
	req := httptest.NewRequest("POST", "/api/v1/nodes/install/relay-status", strings.NewReader(`{"node_id":"n"}`))
	rec := httptest.NewRecorder()
	api.handleRelay(rec, req, j.op, "p", "relay-status")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"can_site":true`) || !strings.Contains(rec.Body.String(), `"domains":["site.example.org"]`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	checkStatus := func(want string, ok bool) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/nodes/install/relay-status", strings.NewReader(`{"node_id":"n"}`))
		w := httptest.NewRecorder()
		api.handleRelay(w, req, j.op, "p", "relay-status")
		var res map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil || res["observation"] != want || (res["healthy"] == true) != ok || (res["site_healthy"] == true) != ok {
			t.Fatalf("%s: %d %s", want, w.Code, w.Body)
		}
	}
	checkStatus("unknown", false)
	exec(`INSERT INTO agent_tasks(id,node_id,agent_id,kind,created_by,payload_json)
 SELECT 'watch','n','a','relay.inspect','axottle-watch',jsonb_build_object('site',site,'backend',backend) FROM core_tcp_relays WHERE node_id='n'`)
	checkStatus("fresh", true)
	exec(`UPDATE agent_tasks SET finished_at=now()-interval '12 minutes' WHERE id='watch'`)
	checkStatus("stale", false)
	exec(`UPDATE agent_tasks SET status='leased',finished_at=NULL WHERE id='watch'`)
	checkStatus("pending", false)
	exec(`UPDATE agent_tasks SET status='succeeded',finished_at=now() WHERE id='watch'; UPDATE agents SET last_heartbeat_at=now()-interval '15 minutes' WHERE id='a'`)
	checkStatus("offline", false)
	exec(`UPDATE agents SET last_heartbeat_at=now() WHERE id='a'`)
	checkStatus("fresh", true)
	if e := j.changeRelay(ctx, "relay-switch"); e == nil {
		t.Fatal("backend changed underneath page")
	}
	previous := api.install.verifySite
	api.install.verifySite = func(_ context.Context, c tcprelay.Config) error {
		if c.Site.Template == "textbench" {
			return errors.New("injected certificate failure")
		}
		return nil
	}
	s.Template = "textbench"
	if e := j.changeRelay(ctx, "relay-site"); e == nil || !strings.Contains(e.Error(), "Прежняя конфигурация") {
		t.Fatal(e)
	}
	read("inkdown")
	api.install.verifySite = previous
	q.Enabled = false
	q.Site = nil
	if e := j.changeRelay(ctx, "relay-site"); e != nil {
		t.Fatal(e)
	}
	read("")
}
