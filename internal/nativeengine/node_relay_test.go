package nativeengine

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/axottle/internal/flowconfig"
	"github.com/looksmm/axottle/internal/tcprelay"
)

func TestRelayInstallIsolation(t *testing.T) {
	q := setupRequest{setupSSH: setupSSH{IP: "1.2.3.4", Port: 22}, Name: "Relay-1", Mode: "relay", DNS: "manual", Cert: "none", Conn: "c", RelayTarget: "bridge", RelayLimit: 256, NodePort: 443}
	if !q.normalize() || !q.valid() {
		t.Fatal("valid relay rejected")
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
		func(v *setupRequest) { v.Primary = true }, func(v *setupRequest) { v.NodePort = v.Port }, func(v *setupRequest) { v.Mode = "create_new"; v.Primary = true },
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
	exec(tcprelay.Schema)
	exec(`CREATE TABLE core_flow_apply_operations(project_id text, status text);
 UPDATE nodes SET node_type='relay',runtime_mode='systemd_relay',ip='1.2.3.4',connection_id='c',node_port=8443 WHERE id='n';
 INSERT INTO nodes(id,project_id,ip,name,domain,management_mode,status,connection_id,remnawave_node_id) VALUES('bridge','p','5.6.7.8','RU-test','bridge.example.org','axottle_managed','active','c','remote');
 INSERT INTO connection_bundles(id,project_id,name,status,work_state,active_version_id,draft_version_id)VALUES('flow','p','flow','applied','applied','v','draft');
 INSERT INTO flow_graphs(id,bundle_id,version_id) VALUES('g','flow','draft');
 INSERT INTO flow_blocks(id,bundle_id,graph_id,type,data_json) VALUES('b','flow','g','entry_node','{"assigned_node_ids":["bridge"]}');
 INSERT INTO node_config_contributions(id,node_id,bundle_id,version_id,profile_role,status,body_fragment_json) VALUES('contrib','bridge','flow','v','entry','active','{"inbounds":[{"port":443,"protocol":"vless","streamSettings":{"network":"xhttp","security":"reality","realitySettings":{"serverNames":["bridge.example.org"]}}}]}');
 INSERT INTO core_tcp_relays VALUES('n','bridge','1.2.3.4',8443,'5.6.7.8','bridge.example.org',256,'verified',now());`)
	ctx := t.Context()
	if _, err := resolveRelay(ctx, db, "p", "c", "1.2.3.4", 8443, 256, "bridge"); err != tcprelay.ErrBinding {
		t.Fatalf("entry without a live agent accepted: %v", err)
	}
	exec(`INSERT INTO agents(id,node_id,auth_token_hash,status,last_heartbeat_at)
 VALUES('bridge-a','bridge','bridge-hash','online',now()-interval '15 minutes')`)
	if pairs, err := tcprelay.Available(ctx, db, "p"); err != nil || len(pairs) != 0 {
		t.Fatalf("stale bridge still offered: %v %v", pairs, err)
	}
	exec(`UPDATE agents SET last_heartbeat_at=now() WHERE node_id='bridge'`)
	cfg, err := resolveRelay(ctx, db, "p", "c", "1.2.3.4", 8443, 256, "bridge")
	if err != nil || !cfg.Valid() {
		t.Fatal(cfg, err)
	}
	for _, scope := range [][2]string{{"other", "c"}, {"p", "other"}} {
		if _, err = resolveRelay(ctx, db, scope[0], scope[1], "1.2.3.4", 8443, 256, "bridge"); err == nil {
			t.Fatal("cross-scope relay permitted")
		}
	}
	update := func(body string, can bool, code int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("PUT", "/configurator", strings.NewReader(body))
		flowconfig.Serve(w, r, db, "p", "flow", can)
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
	update(valid, true, 200)
	d := update(`{"fingerprint":"firefox"}`, true, 200)
	if d["tcp_relays"].(map[string]any)["bridge"] != "n" {
		t.Fatal("unrelated edit lost relay")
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
	exec("UPDATE nodes SET ip='5.6.7.9' WHERE id='bridge'")
	update(valid, true, 409)
	update(`{"tcp_relays":{}}`, true, 200)
}
