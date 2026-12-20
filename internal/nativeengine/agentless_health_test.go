package nativeengine

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAgentlessHealthAndTaskQueue(t *testing.T) {
	f := newAgentModeFixture(t)
	for _, table := range strings.Fields("health_incident_mutes connection_bundles connection_bundle_nodes node_config_contributions health_unit_status core_flow_apply_operations health_actions health_node_status_ext") {
		f.exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	f.exec(`UPDATE admins SET permissions='["nodes.view","nodes.edit","nodes.operate","health.view"]';
 INSERT INTO nodes(id,project_id,name,ip,status,management_mode) VALUES
 ('stub','p','Stub','192.0.2.3','active','agentless');
 INSERT INTO health_node_status_ext(node_id,reachability_status,services_status,failure_cause)
 VALUES ('n','reachable','down','old service failure');
 INSERT INTO health_actions(id,target_type,target_id,action_type)
 VALUES ('recover','node','n','restart_remnanode')`)
	get := func(path string, target any) {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/v1/health/"+path, nil)
		r.Header.Set(nativeSessionHeader, "mode-session")
		r.Header.Set("X-Axottle-Project", "p")
		w := httptest.NewRecorder()
		if !f.Handle(w, r) || w.Code != 200 || json.Unmarshal(w.Body.Bytes(), target) != nil {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	summary := func(offline, agentless int) {
		t.Helper()
		var s struct {
			Incidents int `json:"active_incidents"`
			Proposed  int `json:"proposed_actions"`
			Nodes     struct{ Agentless int }
			Agents    struct{ Total, Offline int }
		}
		get("summary", &s)
		if s.Incidents != offline || s.Proposed != offline || s.Nodes.Agentless != agentless ||
			s.Agents.Total != offline || s.Agents.Offline != offline {
			t.Fatalf("want %d offline, %d agentless, got %+v", offline, agentless, s)
		}
	}
	summary(1, 1)
	job, err := f.startNodeRegionCheck(t.Context(), "n", "p")
	if err != nil || job.State != "pending" {
		t.Fatal(job, err)
	}
	f.panel("POST", "/n/agent-mode", modeWithoutAgent, 200)
	summary(0, 2)
	f.check("SELECT state='canceled' AND finished_at IS NOT NULL FROM node_egress_region_checks WHERE node_id='n'")
	if f.pendingRegions["a"] != nil {
		t.Fatal("canceled job remains in the regional polling queue")
	}

	var list struct{ Nodes []map[string]any }
	get("nodes", &list)
	var detail map[string]any
	get("nodes/n", &detail)
	if len(list.Nodes) != 2 || list.Nodes[0]["node_id"] != "n" {
		t.Fatal(list)
	}
	for _, item := range []map[string]any{list.Nodes[0], detail} {
		if item["agent_status"] != "agentless" || item["reachability_status"] != "reachable" ||
			item["failure_cause"] != nil || item["cpu_percent"] != nil || item["last_heartbeat_at"] != nil {
			t.Fatal(item)
		}
	}
	id, _, _, err := f.runAgentTaskSync(t.Context(), "n", "relay.inspect", nil, "test", time.Second)
	if !errors.Is(err, errAgentUnavailable) || id != "" {
		t.Fatalf("unexpected task %q, err=%v", id, err)
	}
	f.check("SELECT NOT EXISTS(SELECT FROM agent_tasks WHERE node_id='n' AND status='pending')")
	f.panel("POST", "/n/agent-mode", modeWithAgent, 200)
	summary(1, 1)
	if previous := f.loadNodeRegionCheck(t.Context(), "n", "p"); previous.State != "canceled" {
		t.Fatal(previous)
	}
}
