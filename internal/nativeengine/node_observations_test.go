package nativeengine

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
)

type observationFixture struct{ agentModeFixture }

func newObservationFixture(t *testing.T) observationFixture {
	t.Helper()
	f := newAgentModeFixture(t)
	for _, table := range strings.Fields("node_groups node_group_members node_config_contributions connection_bundles remnawave_nodes_snapshot remnawave_connections node_services flow_generated_resources health_incident_mutes connection_bundle_nodes health_unit_status core_flow_apply_operations health_actions health_node_status_ext") {
		f.exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	f.exec(tcprelaystore.Schema)
	f.exec(`UPDATE admins SET permissions='["nodes.view","nodes.operate","health.view"]';
 UPDATE nodes SET country_code='NL',last_seen_at=now(),agent_status='online' WHERE id='n';
 UPDATE agents SET role='node',status='online',enrolled_at=now()-interval '10 minutes',last_heartbeat_at=now(),last_metrics_at=now(),hostname='new-host' WHERE id='a';
 INSERT INTO node_current_status(node_id,last_heartbeat_at,agent_status,cpu_percent,mem_percent,disk_percent,services_json)
 VALUES('n',now(),'online',98,99,97,'{"old":"active"}');
 DELETE FROM node_metrics`)
	return observationFixture{f}
}

func (f observationFixture) get(path string) map[string]any {
	f.Helper()
	req := httptest.NewRequest("GET", "/api/v1/"+path, nil)
	req.Header.Set(nativeSessionHeader, "mode-session")
	req.Header.Set("X-Axottle-Project", "p")
	w := httptest.NewRecorder()
	var data map[string]any
	if !f.Handle(w, req) || w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil {
		f.Fatalf("GET %s %d %s", path, w.Code, w.Body.String())
	}
	return data
}

func (f observationFixture) views() map[string]map[string]any {
	f.Helper()
	return map[string]map[string]any{
		"card":        f.get("nodes/n"),
		"list":        f.get("nodes")["nodes"].([]any)[0].(map[string]any),
		"directory":   f.get("nodes/n?view=directory"),
		"host":        f.get("nodes/n/agent/host")["host"].(map[string]any),
		"health":      f.get("health/nodes/n"),
		"health list": f.get("health/nodes")["nodes"].([]any)[0].(map[string]any),
	}
}

func TestNodeObservationHeartbeat(t *testing.T) {
	f := newObservationFixture(t)
	for _, tc := range []struct {
		name, heartbeat, want string
		hasTime               bool
	}{
		{"current", "now()", "online", true},
		{"at enrollment", "enrolled_at", "offline", true},
		{"stale despite service contact", "now()-interval '150 seconds'", "offline", true},
		{"missing", "NULL", "offline", false},
		{"future", "now()+interval '45 seconds'", "offline", false},
		{"before enrollment", "now()-interval '12 seconds'", "offline", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "before enrollment" {
				f.exec("UPDATE agents SET enrolled_at=now()-interval '5 seconds'")
			}
			f.exec("UPDATE agents SET last_heartbeat_at=" + tc.heartbeat)
			views := f.views()
			for label, doc := range views {
				if doc["agent_status"] != tc.want || (doc["last_heartbeat_at"] != nil) != tc.hasTime {
					t.Errorf("%s: status=%v heartbeat=%v", label, doc["agent_status"], doc["last_heartbeat_at"])
				}
			}
			agent := f.get("nodes/n/agent")["agent"].(map[string]any)
			dir := views["directory"]["directory"].(map[string]any)
			if agent["status"] != tc.want || (agent["last_heartbeat_at"] != nil) != tc.hasTime || (dir["heartbeat_at"] != nil) != tc.hasTime {
				t.Errorf("agent=%v heartbeat=%v directory=%v", agent["status"], agent["last_heartbeat_at"], dir["heartbeat_at"])
			}
			summary := f.get("health/summary")
			if (summary["nodes_online"] == float64(1)) != (tc.want == "online") || (summary["active_incidents"] == float64(1)) != (tc.want == "offline") {
				t.Errorf("online=%v incidents=%v", summary["nodes_online"], summary["active_incidents"])
			}
			sec, err := readSecurity(t.Context(), f.db, "p", "n", 60)
			if err != nil || len(sec) != 1 || sec[0].Online != (tc.want == "online") {
				t.Errorf("security %+v %v", sec, err)
			}
		})
	}
}

func TestNodeObservationMetrics(t *testing.T) {
	f := newObservationFixture(t)
	f.exec(`INSERT INTO node_metrics(node_id,agent_id,ts,cpu_percent,mem_total_bytes,mem_used_bytes,disk_total_bytes,disk_used_bytes,extra_json) VALUES
 ('n','a',now()-interval '1 minute',9,100,23,100,44,'{}'),
 ('n','a',now()-interval '1 minute',11,100,23,100,44,'{}'),
 ('n','other',now(),55,100,91,100,92,'{}'),
 ('n','a',now()+interval '10 seconds',66,100,79,100,84,jsonb_build_object('received_at',now()-interval '20 minutes')),
 ('n','a',now()+interval '10 minutes',77,100,80,100,81,'{}')`)
	check := func(cpu, memory, disk any) {
		t.Helper()
		for name, doc := range f.views() {
			if doc["cpu_percent"] != cpu || doc["mem_percent"] != memory || doc["disk_percent"] != disk {
				t.Errorf("%s got %v/%v/%v, want %v/%v/%v", name, doc["cpu_percent"], doc["mem_percent"], doc["disk_percent"], cpu, memory, disk)
			}
		}
	}
	check(11., 23., 44.)
	f.exec(`INSERT INTO node_metrics(node_id,agent_id,ts,cpu_percent,mem_total_bytes,mem_used_bytes,disk_total_bytes,disk_used_bytes,extra_json)
 VALUES ('n','a',now(),0,100,0,100,172,'{"mem_missing":true,"rx_missing":true}')`)
	check(0., nil, nil)
	host := f.get("nodes/n/agent/host")["host"].(map[string]any)
	if host["mem_used_bytes"] != nil || host["disk_used_bytes"] != nil || host["net_rx_bps"] != nil {
		t.Errorf("invalid observations shown as idle: %v", host)
	}
	f.exec("UPDATE agents SET enrolled_at=now()-interval '2 hours';UPDATE node_metrics SET ts=now()-interval '20 minutes'")
	check(nil, nil, nil)
}

func TestNodeObservationRegistration(t *testing.T) {
	f := newObservationFixture(t)
	f.exec(`INSERT INTO node_metrics(node_id,agent_id,ts,cpu_percent,extra_json)
 VALUES('n','a',now()+interval '20 seconds',71,jsonb_build_object('received_at',now()));
 INSERT INTO node_services(node_id,agent_id,name,state) VALUES ('n','a','test','active')`)
	req := httptest.NewRequest("POST", "/agent/v1/enroll", strings.NewReader(`{"enrollment_token":"`+modeInvitation+`","hostname":"replacement"}`))
	w := httptest.NewRecorder()
	f.agents.handleEnroll(w, req)
	if w.Code != 200 {
		t.Fatalf("enrollment: %d", w.Code)
	}
	agent := f.get("nodes/n/agent")["agent"].(map[string]any)
	if agent["id"] != "a" || agent["status"] != "online" || agent["last_metrics_at"] != nil {
		t.Errorf("registration id=%v status=%v metrics=%v", agent["id"], agent["status"], agent["last_metrics_at"])
	}
	for name, doc := range f.views() {
		if doc["agent_status"] != "online" || doc["cpu_percent"] != nil || doc["metrics_at"] != nil || hasOldService(doc) {
			t.Errorf("%s after registration status=%v cpu=%v metrics=%v services=%v", name, doc["agent_status"], doc["cpu_percent"], doc["metrics_at"], doc["services"])
		}
	}
	f.exec("UPDATE nodes SET management_mode='agentless' WHERE id='n'")
	host := f.get("nodes/n/agent/host")["host"].(map[string]any)
	if host["agent_status"] != "agentless" || host["hostname"] != nil || host["cpu_percent"] != nil || host["last_heartbeat_at"] != nil {
		t.Errorf("agentless host=%v", host)
	}
	f.check("SELECT count(*)=1 FROM node_metrics WHERE node_id='n'")
}
func hasOldService(doc map[string]any) bool {
	services, _ := doc["services"].(map[string]any)
	return services["old"] != nil
}

func TestNodeObservationGuardHistory(t *testing.T) {
	f := newObservationFixture(t)
	f.exec(`UPDATE agents SET capabilities_json='{"can_apply_firewall":true}' WHERE id='a';
 INSERT INTO agent_tasks(id,node_id,agent_id,kind,status,created_at,finished_at,payload_json) VALUES
 ('old-guard','n','a','egress_guard.status','failed',now()-interval '11 minutes',now()-interval '1 minute',
 '{"node_id":"n","version":1,"hash":"aa83864a11581a443b6fcfd1cbe64e511f960454fc16d9a93c344f954c173c6f","rules":[{"id":"smtp","enabled":true,"ports":[25,465,587,2525],"protocol":"tcp","action":"reject"}]}')`)
	read := func(want string, hasTime bool) {
		t.Helper()
		nodes, err := readSecurity(t.Context(), f.db, "p", "n", 60)
		if err != nil || len(nodes) != 1 {
			t.Fatalf("security: %v %v", nodes, err)
		}
		n := nodes[0]
		if n.Egress != want || (n.EgressAt != nil) != hasTime || len(n.Rules) != 1 {
			t.Fatalf("want %s, obtained %s, timestamp=%v, rules=%d", want, n.Egress, n.EgressAt, len(n.Rules))
		}
	}
	read("missing", false)
	f.exec("UPDATE agent_tasks SET created_at=now()-interval '90 seconds' WHERE id='old-guard'")
	read("failed", true)
}

func TestNodeObservationDelayedReport(t *testing.T) {
	for path, payload := range map[string]string{
		"heartbeat": `{"hostname":"previous-host"}`,
		"metrics":   `{"cpu_percent":71}`,
		"services":  `{"services":[{"name":"old","state":"active"}]}`,
	} {
		t.Run(path, func(t *testing.T) {
			f := pollFixture(t)
			f.exec("CREATE TABLE node_services (LIKE public.node_services INCLUDING ALL);DELETE FROM node_metrics")
			// The previous installation authenticated before a replacement registered.
			// Hold its upload until the registration has changed in the database.
			body := modeTestUpload(func(buf []byte) (int, error) {
				f.exec("UPDATE agents SET auth_token_hash='replacement',hostname='replacement',enrolled_at=now(),last_heartbeat_at=now(),last_metrics_at=NULL,status='online' WHERE id='a'")
				return copy(buf, payload), io.EOF
			})
			r := httptest.NewRequest("POST", "/agent/v1/"+path, body)
			r.Header.Set("Authorization", "Bearer "+pollFixtureToken)
			w := httptest.NewRecorder()
			if !f.agents.Handle(w, r) || w.Code != 401 {
				t.Errorf("%s unexpectedly returned %d", path, w.Code)
			}
			f.check("SELECT hostname='replacement' AND last_heartbeat_at=enrolled_at AND last_metrics_at IS NULL FROM agents WHERE id='a'")
			f.check("SELECT NOT EXISTS(SELECT FROM node_metrics) AND NOT EXISTS(SELECT FROM node_services) AND NOT EXISTS(SELECT FROM node_current_status)")
		})
	}
}

func TestNodeObservationNoCurrentAgent(t *testing.T) {
	f := newObservationFixture(t)
	f.exec(`INSERT INTO node_metrics(node_id,agent_id,ts,cpu_percent) VALUES('n','a',now(),11);
 INSERT INTO node_services(node_id,agent_id,name,state) VALUES('n','a','test','active')`)
	current := func(path, key string) int { return len(f.get("nodes/n/agent/" + path)[key].([]any)) }
	services := func() int { return current("services?view=current", "services") }
	chart := func() int { return current("metrics?view=chart", "samples") }
	if services() != 1 || chart() != 1 {
		t.Fatal("missing initial observations")
	}
	f.exec("UPDATE nodes SET management_mode='agentless' WHERE id='n'")
	if services() != 0 || chart() != 0 {
		t.Error("agentless node advertised current observations")
	}
	f.exec("UPDATE nodes SET management_mode='axottle_managed' WHERE id='n';DELETE FROM agents")
	for name, doc := range f.views() {
		if doc["agent_status"] != "not_installed" || doc["cpu_percent"] != nil || doc["last_heartbeat_at"] != nil || hasOldService(doc) {
			t.Errorf("%s reused a cached observation, status=%v cpu=%v heartbeat=%v services=%v", name, doc["agent_status"], doc["cpu_percent"], doc["last_heartbeat_at"], doc["services"])
		}
	}
	if f.get("nodes/n/agent")["agent"] != nil {
		t.Error("missing registration returned an agent")
	}
}

func TestNodeObservationStorageWindow(t *testing.T) {
	f := newObservationFixture(t)
	get := func() map[string]any { return f.get("nodes/n/agent/metrics?view=chart&range=1h") }
	if get()["storage"] != nil {
		t.Fatal("empty readings produced a disk report")
	}
	f.exec(`INSERT INTO node_metrics(node_id,agent_id,ts,disk_total_bytes,disk_used_bytes,extra_json) VALUES
 ('n','a',now()-interval '11 minutes',10000,5000,'{}'),
 ('n','a',now()-interval '9 minutes',8000,4000,'{}'),
 ('n','a',now()-interval '3 minutes',8000,3500,'{}'),
 ('n','a',now()-interval '10 seconds',8000,0,'{"disk_missing":true}'),
 ('n','a',now(),8000,10000,'{}')`)
	report := get()["storage"].(map[string]any)
	if report["stable"] != true || report["total"] != float64(8000) || report["used"] != float64(3500) || report["first_used"] != float64(4000) {
		t.Fatal(report)
	}
	f.exec(`INSERT INTO node_metrics(node_id,agent_id,ts,disk_total_bytes,disk_used_bytes) VALUES ('n','a',now()-interval '6 minutes',6000,300)`)
	if get()["storage"].(map[string]any)["stable"] != false {
		t.Fatal("resize hidden")
	}
	f.exec("UPDATE nodes SET management_mode='agentless'")
	if get()["storage"] != nil {
		t.Fatal("agentless disk report")
	}
}
