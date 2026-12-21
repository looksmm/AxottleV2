package nativeengine

import (
	"crypto/sha256"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestAgentlessEmptyPoll(t *testing.T) {
	f := newAgentModeFixture(t)
	f.exec("UPDATE agent_tasks SET status='succeeded', finished_at=now()-interval '1 hour' WHERE node_id='n'")
	const token = "test-review-poll-idle"
	f.agents.authCache[sha256.Sum256([]byte(token))] = AgentIdentity{ID: "a", NodeID: "n", Role: "node", credentialHash: "hash", VerifiedAt: time.Now()}
	req := httptest.NewRequest("GET", "/agent/v1/tasks/poll?wait=0", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	if !f.agents.Handle(w, req) || w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.panel("POST", "/n/agent-mode", modeWithoutAgent, 409)
}

func TestAgentlessRegion(t *testing.T) {
	for _, scenario := range []string{"roundtrip", "completed"} {
		t.Run(scenario, func(t *testing.T) {
			f := newAgentModeFixture(t)
			const token = "testprefix12-fixture"
			hash, err := bcrypt.GenerateFromPassword([]byte(token), bcrypt.MinCost)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.db.Exec("UPDATE agents SET auth_token_hash=$1,auth_token_prefix='testprefix12' WHERE id='a'", string(hash)); err != nil {
				t.Fatal(err)
			}
			other := NewAPIPlane(f.db, NewAgentPlane(f.db, nil))
			j, err := other.startNodeRegionCheck(t.Context(), "n", "p")
			if err != nil || j.State != "pending" {
				t.Fatal(err, j)
			}
			report := func(method string) int {
				r := httptest.NewRequest(method, "/agent-policy/v1/region/a", strings.NewReader(`{"id":"`+j.ID+`","rows":[{"mode":"direct"},{"mode":"warp"},{"mode":"psiphon"}]}`))
				r.Header.Set("Authorization", "Bearer "+token)
				w := httptest.NewRecorder()
				if !other.HandleRegionAgent(w, r) {
					t.Fatal("unhandled")
				}
				return w.Code
			}
			if scenario == "roundtrip" {
				f.panel("POST", "/n/agent-mode", modeWithoutAgent, 200)
				f.check("SELECT state='canceled' FROM node_egress_region_checks WHERE node_id='n'")
				f.panel("POST", "/n/agent-mode", modeWithAgent, 200)
				if prior := other.loadNodeRegionCheck(t.Context(), "n", "p"); prior.State == "pending" {
					t.Fatal("canceled job still pending", prior)
				}
				if report("GET") == 200 {
					t.Error("canceled job issued again")
				}
				if report("POST") == 204 {
					t.Error("canceled result acknowledged")
				}
			} else {
				if report("GET") != 200 || report("POST") != 204 {
					t.Fatal("expected to see accepted region report")
				}
				f.check("SELECT state='done' FROM node_egress_region_checks WHERE node_id='n'")
				f.panel("POST", "/n/agent-mode", modeWithoutAgent, 409)
			}
		})
	}
}

func TestAgentlessMixedFlow(t *testing.T) {
	f := newAgentModeFixture(t)
	for _, table := range strings.Fields("node_services node_config_contributions connection_bundles connection_bundle_versions health_unit_status core_flow_apply_operations node_groups node_group_members external_probe_results external_probe_providers synthetic_probes connection_bundle_nodes health_incident_mutes") {
		f.exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	f.exec(`INSERT INTO connection_bundles(id,project_id,name,status,work_state,active_version_id)VALUES('flow','p','Flow','applied','applied','v');
 INSERT INTO nodes(id,project_id,name,ip,status,management_mode) VALUES ('stub','p','Stub','192.0.2.3','active','agentless');
 INSERT INTO node_config_contributions(id,node_id,bundle_id,version_id,profile_role,status,applied_at) VALUES('contrib','n','flow','v','entry','active',now()-interval '2 hours'),('other','stub','flow','v','exit','active',now()-interval '2 hours');
 UPDATE agents SET last_metrics_at=now() WHERE id='a';
 INSERT INTO node_metrics(node_id,agent_id,cpu_percent,ts) VALUES ('n','a',15,now());
 INSERT INTO node_current_status(node_id,cpu_percent,updated_at) VALUES('n',15,now())`)
	w := httptest.NewRecorder()
	f.writeFlowAnalytics(w, t.Context(), "p", "flow")
	var response struct {
		Flows []struct {
			Applied  int            `json:"applied_nodes"`
			Capacity map[string]any `json:"capacity"`
		}
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || len(response.Flows) != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	capacity := response.Flows[0].Capacity
	if response.Flows[0].Applied != 2 || capacity["code"] != "capacity_ok" || capacity["expected_evidence"] != float64(1) ||
		capacity["agentless_nodes"] != float64(1) || capacity["max_utilization_node_id"] != "n" || capacity["max_utilization_node_name"] != "Node" {
		t.Error(capacity)
	}
	f.exec(`UPDATE agents SET enrolled_at=now()-interval '1 day',last_heartbeat_at=now(),status='online';
 UPDATE node_metrics SET ts=now()-interval '20 minutes'`)
	w = httptest.NewRecorder()
	f.writeFlowAnalytics(w, t.Context(), "p", "flow")
	response.Flows = nil
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || len(response.Flows) != 1 ||
		response.Flows[0].Capacity["code"] != "capacity_stale" || response.Flows[0].Capacity["max_utilization_node_id"] != nil {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestAgentlessPool(t *testing.T) {
	f := newAgentModeFixture(t)
	for _, table := range strings.Fields("node_services node_config_contributions connection_bundles connection_bundle_versions node_groups node_group_members") {
		f.exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	f.exec(`INSERT INTO connection_bundles(id,project_id,name,status,work_state,active_version_id)VALUES('flow','p','Flow','applied','applied','v');
 INSERT INTO connection_bundle_versions(id,bundle_id,version_number,version_type,graph_snapshot_json) VALUES ('v','flow',1,'applied','{"blocks":[{"id":"block","type":"transit_node","data":{"node_group_id":"pool"}}]}');
 INSERT INTO node_groups(id,project_id,name) VALUES ('pool','p','Pool');
 INSERT INTO node_group_members(node_id,group_id) VALUES('n','pool');
 INSERT INTO node_config_contributions(id,node_id,bundle_id,version_id,profile_role,status,applied_at) VALUES('contrib','n','flow','v','transit','active',now()-interval '2 hours')`)
	f.panel("POST", "/n/agent-mode", modeWithoutAgent, 200)
	out, err := f.poolCoverage(t.Context(), "p", "flow")
	if err != nil {
		t.Fatal(err)
	}
	if out["flow"]["status"] != "unknown" || out["flow"]["freshness"] != "unknown" {
		t.Error(out["flow"])
	}
	f.panel("POST", "/n/agent-mode", modeWithAgent, 200)
	out, err = f.poolCoverage(t.Context(), "p", "flow")
	if err != nil || out["flow"]["status"] != "critical" {
		t.Fatal(out, err)
	}
	f.exec(`INSERT INTO nodes(id,project_id,name,ip,status,management_mode) VALUES ('stub','p','Stub','192.0.2.3','active','agentless');
 INSERT INTO node_group_members(node_id,group_id) VALUES('stub','pool');
 INSERT INTO node_config_contributions(id,node_id,bundle_id,version_id,profile_role,status,applied_at) VALUES('other','stub','flow','v','transit','active',now()-interval '2 hours');
 UPDATE agents SET last_heartbeat_at=now(),status='online';
 INSERT INTO node_services(node_id,agent_id,name,state) VALUES('n','a','docker:remnanode','active')`)
	out, err = f.poolCoverage(t.Context(), "p", "flow")
	if err != nil || out["flow"]["code"] != "pool_ok" || out["flow"]["expected_evidence"] != 1 || out["flow"]["available_evidence"] != 1 {
		t.Fatal(out, err)
	}
	detail := out["flow"]["pools"].([]flowCell)[0]
	if detail["agentless_members"] != 1 || detail["unknown_runtime_members"] != 0 {
		t.Fatal(detail)
	}
	f.exec(`UPDATE node_services SET state='failed'`)
	out, err = f.poolCoverage(t.Context(), "p", "flow")
	if err != nil || out["flow"]["code"] != "pool_member_degraded" {
		t.Fatal(out, err)
	}
	ids := out["flow"]["pools"].([]flowCell)[0]["failed_node_ids"].([]string)
	if len(ids) != 1 || ids[0] != "n" {
		t.Fatal(ids)
	}
}

func TestAgentlessAvailability(t *testing.T) {
	f := newAgentModeFixture(t)
	f.exec(`UPDATE admins SET permissions='["nodes.view","nodes.edit","nodes.operate","health.view"]';
 CREATE TABLE core_tcp_relays(node_id text,target_id text,port int,server_name text,updated_at timestamptz,target_ip text,listen_ip text,state text);
 CREATE TABLE axottle_path_history(project_id text, node_id text, source text, ts bigint, reading jsonb);
 INSERT INTO axottle_path_history SELECT 'p','n','xray',extract(epoch from now())::bigint,jsonb_build_object('code','failed','at',extract(epoch from now())::bigint,'total',1,'ok',0);
 INSERT INTO system_settings(key,value_json) SELECT 'availability.v1.n',jsonb_build_object('project','p','agent','a','ip','192.0.2.1','host','','sources',jsonb_build_object('xray',reading)) FROM axottle_path_history`)
	check := func() {
		r := httptest.NewRequest("GET", "/api/v1/health/availability?node_id=n", nil)
		r.Header.Set(nativeSessionHeader, "mode-session")
		r.Header.Set("X-Axottle-Project", "p")
		w := httptest.NewRecorder()
		if !f.Handle(w, r) || w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var report struct {
			Nodes []struct {
				Sources map[string]any
				History []struct{ Source string }
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil || len(report.Nodes) != 1 || report.Nodes[0].Sources["xray"] == nil || len(report.Nodes[0].History) != 1 || report.Nodes[0].History[0].Source != "xray" {
			t.Fatal(err, w.Body.String())
		}
	}
	check()
	f.panel("POST", "/n/agent-mode", modeWithoutAgent, 200)
	check()
}

func TestAgentlessSecurityCanceled(t *testing.T) {
	f := newAgentModeFixture(t)
	f.exec(`UPDATE agent_tasks SET agent_id='a',status='pending',created_at=now()-interval '4 minutes' WHERE id='expired'; UPDATE agents SET capabilities_json='{"can_security_check":true}'`)
	f.panel("POST", "/n/agent-mode", modeWithoutAgent, 200)
	f.panel("POST", "/n/agent-mode", modeWithAgent, 200)
	f.agentPost("heartbeat", "{}", 200)
	list, err := readSecurity(t.Context(), f.db, "p", "n", 0)
	if err != nil || len(list) != 1 {
		t.Fatal(err, list)
	}
	f.check("SELECT status='canceled' FROM agent_tasks WHERE id='expired'")
	if list[0].Check != "missing" || list[0].Checked != nil {
		t.Errorf("canceled task shown as %s, checked at %v", list[0].Check, list[0].Checked)
	}
	f.exec("INSERT INTO agent_tasks(id,node_id,kind,agent_id,status,finished_at) VALUES('failure','n','security.check','a','failed',now())")
	list, err = readSecurity(t.Context(), f.db, "p", "n", 0)
	if err != nil || len(list) != 1 || list[0].Check != "failed" || list[0].Checked == nil {
		t.Fatal(err, list)
	}
}

func TestAgentlessEnrollmentScope(t *testing.T) {
	f := newAgentModeFixture(t)
	f.panel("POST", "/n/agent-mode", modeWithoutAgent, 200)
	f.panel("POST", "/n/agent-mode", modeWithAgent, 200)
	f.exec("UPDATE nodes SET project_id='q' WHERE id='n'")
	r := httptest.NewRequest("POST", "/agent/v1/enroll", strings.NewReader(`{"enrollment_token":"`+modeInvitation+`"}`))
	w := httptest.NewRecorder()
	f.agents.handleEnroll(w, r)
	if w.Code != 409 {
		t.Fatalf("moved node: %d", w.Code)
	}
	f.check("SELECT used_at IS NULL FROM agent_enrollment_tokens WHERE id='invite'")
	f.check("SELECT auth_token_hash='hash' FROM agents WHERE id='a'")
}

func TestAgentlessRegionProjectHistory(t *testing.T) {
	f := newAgentModeFixture(t)
	job, err := f.startNodeRegionCheck(t.Context(), "n", "p")
	if err != nil || job.ID == "" {
		t.Fatal(err, job)
	}
	f.exec(`UPDATE node_egress_region_checks SET state='done',finished_at=now(),rows_json='[{"mode":"direct","ip":"192.0.2.1"}]';
 UPDATE nodes SET project_id='q' WHERE id='n'`)
	next, err := f.startNodeRegionCheck(t.Context(), "n", "q")
	if err != nil || next.ID == job.ID || next.State != "pending" {
		t.Fatal(err, next)
	}
	stored := NewAPIPlane(f.db, nil).loadNodeRegionCheck(t.Context(), "n", "q")
	if stored.ID != next.ID || len(stored.Rows) != 0 || stored.FinishedAt != nil {
		t.Fatalf("prior project in new check: %+v", stored)
	}
}
