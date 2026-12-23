package flowtools

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func TestFlowOverview(t *testing.T) {
	db := engineFixture(t, `nodes agents node_services node_metrics node_current_status node_suppressions health_incident_mutes health_actions health_unit_status agent_tasks
 synthetic_probes connection_bundles connection_bundle_nodes core_flow_apply_operations node_config_contributions connection_bundle_versions
 system_settings node_groups node_group_members flow_graphs flow_blocks flow_balancers external_probe_results external_probe_providers flow_destination_failure_windows audit_log`)
	fixtureSQL(t, db, tcprelaystore.Schema)
	fixtureSQL(t, db, `INSERT INTO projects(id,name) VALUES ('outside','Outside');
 INSERT INTO nodes(id,project_id,name,ip,status) VALUES ('n','project','Entry','192.0.2.1','active'),('import','project','Imported','192.0.2.2','imported');
 INSERT INTO agents(id,node_id,auth_token_hash,status,last_heartbeat_at) VALUES('a','n','dummy','online',now());
 UPDATE agents SET last_metrics_at=now() WHERE id='a';
 INSERT INTO node_services(node_id,agent_id,name,state,ts) VALUES('n','a','docker:remnanode','active',now());
 INSERT INTO node_metrics(node_id,agent_id,ts,cpu_percent,mem_total_bytes,mem_used_bytes) VALUES ('n','a',now(),2,100,80);
 INSERT INTO node_current_status(node_id,services_json,cpu_percent,mem_percent,disk_percent) VALUES('n','{"docker:remnanode":"active"}',2,80,10);
 INSERT INTO connection_bundles(id,project_id,name,status,work_state,active_version_id,draft_version_id) VALUES
 ('first','project','First','applied','applied','v1','d1'),('second','project','Second','draft','dirty','v2','d2'),
 ('draft','project','Draft','draft','draft_saved',null,'d3'),('other','outside','Other','applied','applied','v4','d4');
 INSERT INTO connection_bundle_versions(id,bundle_id,version_type,version_number,graph_snapshot_json,applied_at) VALUES
 ('v2','second','applied',1,'{"blocks":[{"id":"block","type":"transit_node","data":{"node_group_id":"pool"}}]}',now()-interval '1 hour');
 INSERT INTO node_groups(id,name,project_id) VALUES ('pool','Transit','project');
 INSERT INTO node_group_members(group_id,node_id) VALUES ('pool','n');
 INSERT INTO node_config_contributions(id,node_id,bundle_id,version_id,profile_role,body_fragment_json,inbound_tags_json,applied_at) VALUES
 ('c1','n','first','v1','entry',to_jsonb(encode(convert_to('{"inbounds":[{"port":443,"protocol":"vless","tag":"rewritten","settings":{"privateKey":"never-serialize"}}]}','utf8'),'base64')),'["original"]',now()-interval '1 hour'),
 ('c2','n','second','v2','transit','{"inbounds":[{"port":443,"protocol":"vless","tag":"owned"},{"port":5678,"protocol":"vless","tag":"unrelated"}]}','["owned"]',now()-interval '1 hour');
 INSERT INTO health_unit_status(connection_unit_id,overall_status,last_checked_at,components_json) VALUES
 ('first','healthy',now()-interval '2 hours','{"routes":{"total":3,"healthy":3}}'),
 ('second','healthy',now(),'{"active_revision":"v2","routes":{"total":2,"healthy":2}}');
 INSERT INTO synthetic_probes(connection_unit_id,probe_level,probe_type,status,latency_ms) VALUES
 ('first','level_1_basic_reachability','tcp','ok',5000),('first','level_4_route_synthetic_probe','connection_path','ok',87);
 INSERT INTO flow_destination_failure_windows(connection_unit_id,node_id,domain,failure_class,source,bucket_start,failures,attempts,affected_sessions) VALUES
 ('first','n','example.test','dns','synthetic_probe',now(),3,4,1),('first','n','example.test','tcp_reset','synthetic_probe',now(),2,4,1),
 ('other','n','private.test','dns','synthetic_probe',now(),10,10,9);
 CREATE FUNCTION report_test() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
 IF NEW.kind<>'listener.inspect' OR NEW.payload_json<>'{"targets":[{"port":443,"protocol":"tcp"}]}'::jsonb THEN RAISE EXCEPTION 'unchecked scope';END IF;
 NEW.status='succeeded';NEW.finished_at=clock_timestamp();
 NEW.result_json='{"targets":[{"protocol":"tcp","port":443,"supported":true,"free":false,"owners":[{"process":"never-serialize"}]}]}';
 RETURN NEW;
 END $$;
 CREATE TRIGGER report BEFORE INSERT ON agent_tasks FOR EACH ROW EXECUTE FUNCTION report_test();`)
	api := nativeengine.NewAPIPlane(db, nil)
	call := func(method, path string, expected int, parts ...string) string {
		t.Helper()
		w := httptest.NewRecorder()
		if !api.Handle(w, fixtureRequest(method, path, "")) || w.Code != expected {
			t.Fatalf("%s HTTP %d %.150s", path, w.Code, w.Body.String())
		}
		s := w.Body.String()
		if strings.Contains(s, "never-serialize") || strings.Contains(s, "private.test") {
			t.Fatalf("%s: private fields leaked", path)
		}
		for _, part := range parts {
			if !strings.Contains(s, part) {
				t.Fatalf("%s missing %s: %.320s", path, part, s)
			}
		}
		return s
	}
	call("GET", "connection-units/first", 200, `"status":"matches_applied"`, `"freshness":"stale"`, `"routes_healthy":false`)
	call("GET", "connection-units/second", 200, `"status":"changes_waiting"`, `"status":"active"`, `"last_checked_at"`)
	call("GET", "connection-units/draft", 200, `"status":"initial_draft"`, `"status":"not_applied"`)
	call("GET", "health/connection-units", 200, `"rows":[`, `"nodes_healthy":1`, `"routes_unknown":3`, `"routes_healthy":2`)
	call("GET", "health/summary", 200, `"open_incidents":0`, `"proposed_actions":0`)
	var summary struct{ Flows []json.RawMessage }
	if err := json.Unmarshal([]byte(call("GET", "health/connection-units/analytics", 200, `"p95_latency_ms":87`, `"code":"capacity_warning"`, `"code":"pool_ok"`, `"healthy_runtime_members":1`)), &summary); err != nil || len(summary.Flows) != 2 {
		t.Fatal("draft in deployed table", err)
	}
	t.Run("catalog and active totals use the same scope as their rows", func(t *testing.T) {
		fixtureSQL(t, db, `INSERT INTO connection_bundles(id,project_id,name,status,work_state,active_version_id)
        VALUES ('arch1','project','Archived','archived','applied','old1'), ('arch2','project','Archived by work state','applied','archived','old2');
        INSERT INTO health_unit_status(connection_unit_id,overall_status,last_checked_at,components_json)
        VALUES ('arch1','healthy',now(),'{}'),('arch2','ok',now(),'{}'),('draft','healthy',now(),'{}'),('other','ok',now(),'{}')`)
		defer fixtureSQL(t, db, `DELETE FROM health_unit_status WHERE connection_unit_id IN ('draft','arch1','arch2','other');
        DELETE FROM connection_bundles WHERE id IN ('arch1','arch2')`)
		for _, c := range []struct {
			filter                         string
			active, live, catalog, healthy int
		}{
			{"", 2, 1, 5, 4}, {"?flow_id=arch1", 0, 0, 1, 1}, {"?flow_id=first", 1, 0, 1, 0}, {"?flow_id=second", 1, 1, 1, 1},
		} {
			var doc struct {
				Flows, Units    []json.RawMessage
				Totals, Summary map[string]int
			}
			raw := call("GET", "health/connection-units/analytics"+c.filter, 200)
			if err := json.Unmarshal([]byte(raw), &doc); err != nil || len(doc.Flows) != c.active || len(doc.Units) != c.catalog || doc.Totals["flows"] != c.active || doc.Totals["healthy"] != c.live || doc.Summary["units_total"] != c.catalog || doc.Summary["units_healthy"] != c.healthy {
				t.Errorf("scope %q: totals %v summary %v, %v", c.filter, doc.Totals, doc.Summary, err)
			}
		}
	})
	fixtureSQL(t, db, `UPDATE nodes SET management_mode='axottle_managed' WHERE id='n';
 INSERT INTO system_settings(key,value_json) VALUES('availability.v1.n','{"signal":{"status":"incident"},"project":"project","ip":"192.0.2.1","host":""}')`)
	call("GET", "health/connection-units/analytics?flow_id=first", 200, `"availability_node":"n"`)
	call("GET", "health/availability", 200, `"name":"Entry"`)
	call("GET", "health/availability?node_id=import", 404)
	call("POST", "health/availability", 405)
	fixtureSQL(t, db, `UPDATE connection_bundle_versions SET status='applied' WHERE id='v2';
 UPDATE health_unit_status SET last_checked_at=now(), overall_status='critical', components_json='{"source":"axottle_xray","active_revision":"v1","entry_checks":[{"name":"entry","status":"failed","code":"timeout"}]}' WHERE connection_unit_id='first'`)
	call("GET", "health/connection-units/analytics", 200, `"draft_pending":true`, `"code":"deployment_applied"`, `"code":"regional_not_configured"`)
	latest := call("GET", "health/connection-units/analytics?flow_id=first", 200, `"code":"tunnel_failed"`)
	if strings.Contains(latest, "p95_latency_ms") || strings.Contains(latest, "never-serialize") {
		t.Fatal("previous success or sensitive field in failed tunnel")
	}
	fixtureSQL(t, db, `INSERT INTO external_probe_providers(id,name,type,status,metadata_json) VALUES
 ('probe-v1-example','IWTSY','iwtsy','enabled',
 jsonb_build_object('project','project','policy','{"interval":30,"targets":[{"node_id":"n","port":443,"address":"192.0.2.1"}]}'::jsonb,
 'readings',jsonb_build_object('n:443',jsonb_build_object('at',extract(epoch from now()-interval '16 minutes')::bigint,'status','partial'))))`)
	call("GET", "health/connection-units/analytics?flow_id=second", 200, `"code":"regional_not_configured"`)
	fixtureSQL(t, db, `UPDATE node_config_contributions SET profile_role='entry' WHERE id='c2'`)
	call("GET", "health/connection-units/analytics?flow_id=second", 200, `"code":"regional_partial"`, `IWTSY · TCP 443`)
	fixtureSQL(t, db, `UPDATE external_probe_providers SET metadata_json=jsonb_set(metadata_json,'{policy,targets,0,port}','22')`)
	call("GET", "health/connection-units/analytics?flow_id=second", 200, `"code":"regional_not_configured"`)
	fixtureSQL(t, db, `UPDATE node_config_contributions SET profile_role='transit' WHERE id='c2'`)
	call("GET", "health/destination-failures?limit=1", 200, `"failures":5`, `"max_confirmed_session_floor":1`, `"visible_domains":1`, `"primary_failure_class":"dns"`, `"top_domains":[`)
	path := "connection-units/verification"
	fixtureSQL(t, db, `INSERT INTO nodes(id,project_id,name,ip) VALUES ('relay','project','Relay One','192.0.2.9');
 INSERT INTO connection_bundle_versions(id,bundle_id,version_type,version_number,graph_snapshot_json) VALUES
 ('v1','first','applied',1,'{"blocks":[{"type":"tcp_relay","data":{"relay_id":"relay","target_id":"n"}}]}'),
 ('d2','second','draft',2,'{"blocks":[{"data":{"node_group_id":"next"}},{"data":{"node_group_id":"next"}}]}'),
 ('v4','other','applied',1,'{"blocks":[{"data":{"node_group_id":"pool"}}]}');
 INSERT INTO node_groups(id,name,project_id,graph_json) VALUES ('next','New pool','project','{"private":"never-serialize"}');`)
	dir := call("GET", "node-groups?view=directory", 200, `"source":"active"`, `"source":"draft"`, `"version_id":"v2"`, `"version_id":"d2"`)
	if strings.Count(dir, `"flow_id":"second"`) != 2 || strings.Contains(dir, `"other"`) || strings.Contains(dir, `"graph"`) || strings.Contains(dir, "192.0.2.") {
		t.Fatalf("unscoped or duplicate directory: %s", dir)
	}
	call("GET", path, 200, `"queued":0`, `"active_version_id":"v1"`, `"relay_name":"Relay One"`)
	call("POST", path+"?flow_id=other", 404)
	call("POST", path+"?flow_id=draft", 404)
	s := call("POST", path, 200, `"queued":1`, `"waiting":0`)
	if strings.Count(s, `"status":"listening"`) != 2 {
		t.Fatalf("shared listeners: %s", s)
	}
	call("POST", path, 200, `"queued":0`)
	fixtureSQL(t, db, `UPDATE agent_tasks SET result_json=jsonb_set(result_json,'{targets,0,free}','true');
 UPDATE health_unit_status SET components_json='{"active_revision":"old"}' WHERE connection_unit_id='second'`)
	call("GET", path, 200, `"status":"missing"`)
	fixtureSQL(t, db, `UPDATE nodes SET management_mode='agentless' WHERE id='n';
 UPDATE node_current_status SET cpu_percent=98,updated_at=now() WHERE node_id='n'`)
	withoutAgent := call("GET", path, 200, `"management_mode":"agentless"`, `"online":false`)
	if strings.Contains(withoutAgent, `"status":"missing"`) {
		t.Fatal("agentless member retained a listener warning")
	}
	call("POST", path, 200, `"queued":0`)
	withoutAgent = call("GET", "health/connection-units/analytics?flow_id=first", 200)
	if strings.Contains(withoutAgent, "capacity_critical") || strings.Contains(withoutAgent, `"cpu":98`) {
		t.Fatal("agentless member retained a load warning")
	}
	call("GET", "connection-units/second", 200, `"freshness":"stale"`, `"routes_healthy":false`)
	fixtureSQL(t, db, `UPDATE admins SET permissions='["connection_units.view"]' WHERE id='operator'`)
	call("GET", path, 200, `"can_check":false`)
	call("POST", path, 403)
	fixtureSQL(t, db, `DROP TABLE flow_destination_failure_windows`)
	call("GET", "health/destination-failures", 503)
}
