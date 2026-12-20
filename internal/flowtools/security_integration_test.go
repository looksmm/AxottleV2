package flowtools

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func TestSecurityProjectBoundary(t *testing.T) {
	db := engineFixture(t, "nodes agents agent_tasks system_settings audit_log security_profiles")
	fixtureSQL(t, db, `INSERT INTO projects(id,name) VALUES ('other','Other');
 INSERT INTO nodes(id,project_id,name,ip,status,management_mode) VALUES ('n','project','One','192.0.2.1','active','axottle_managed'),
 ('x','other','Other','192.0.2.2','active','axottle_managed'),('z','project','Removed','192.0.2.3','removed','axottle_managed');
 INSERT INTO agents(id,node_id,auth_token_hash,status,capabilities_json,last_heartbeat_at)
 SELECT id,id,id,'online','{"can_security_check":true,"can_apply_firewall":true}',now() FROM nodes;
 INSERT INTO security_profiles(id,name,project_id) VALUES('outside','Other','other');
 INSERT INTO security_profiles(id,name,builtin_key) VALUES('shared','Global','strict');
 INSERT INTO agent_tasks(id,node_id,agent_id,kind,payload_json,status,created_at,finished_at)
 VALUES('old','n','n','egress_guard.apply','{"node_id":"n","version":1,"hash":"invalid","rules":[]}', 'succeeded',now()-interval '48 hours',now()-interval '47 hours');
 INSERT INTO admin_projects(admin_id,project_id) VALUES('operator','project');
 UPDATE admins SET global_projects=false,permissions='["nodes.view","nodes.operate"]'`)
	api := nativeengine.NewAPIPlane(db, nil)
	call := func(method, path, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		if !api.Handle(w, fixtureRequest(method, path, body)) || w.Code != want {
			t.Fatalf("%s %s got %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	for _, p := range []string{"security/overview", "security/egress/status", "security/detectors/status", "security-profiles", "nodes/n/security-services/compliance", "nodes/n/agent/tasks/old"} {
		call("GET", p, "", 403)
	}
	call("POST", "nodes/n/agent/tasks", `{"kind":"security.check"}`, 403)
	if strings.Contains(call("GET", "nodes/n/agent/tasks", "", 200), "egress_guard") {
		t.Fatal("task details exposed")
	}
	fixtureSQL(t, db, `UPDATE admins SET permissions='["nodes.view","security.view"]'`)
	if b := call("GET", "security/overview", "", 200); strings.Contains(b, "Other") || strings.Contains(b, "Removed") || !strings.Contains(b, `"egress":"no_reference"`) {
		t.Fatal(b)
	}
	call("POST", "security/check", "{}", 403)
	call("PATCH", "security/schedule", "{}", 403)
	call("POST", "nodes/n/security-services/compliance", "{}", 403)
	fixtureSQL(t, db, `UPDATE admins SET permissions='["nodes.view","nodes.operate","security.manage"]'`)
	call("PATCH", "security-profiles/outside", `{"name":"bad"}`, 404)
	call("DELETE", "security-profiles/outside", "", 404)
	call("DELETE", "security-profiles/shared", "", 404)
	call("POST", "security/check", `{"project":"other","revision":"initial"}`, 400)
	call("POST", "security/check", `{"project":"project","revision":"initial","node_id":"x"}`, 404)
	call("POST", "security/check", `{"project":"project","revision":"initial","kind":"security.apply"}`, 400)
	call("PATCH", "security/schedule", `{"project":"project","revision":"initial","minutes":1}`, 400)
	update := `{"project":"project","revision":"initial","minutes":30}`
	result := call("PATCH", "security/schedule", update, 200)
	call("PATCH", "security/schedule", update, 409)
	var reply struct {
		Schedule struct {
			Revision string
			Minutes  int
		}
	}
	if json.Unmarshal([]byte(result), &reply) != nil || reply.Schedule.Minutes != 30 || reply.Schedule.Revision == "" {
		t.Fatal(result)
	}
	fixtureSQL(t, db, `UPDATE agent_tasks SET payload_json='{"node_id":"n","version":1,"hash":"aa83864a11581a443b6fcfd1cbe64e511f960454fc16d9a93c344f954c173c6f","rules":[{"id":"smtp","enabled":true,"ports":[25,465,587,2525],"protocol":"tcp","action":"reject"}]}'`)
	req := fmt.Sprintf(`{"project":"project","revision":%q}`, reply.Schedule.Revision)
	for _, want := range []string{`"queued":2`, `"queued":0`} {
		if v := call("POST", "security/check", req, 200); !strings.Contains(v, want) {
			t.Fatal(v)
		}
	}
	var total, valid, audit int
	if err := db.QueryRow(`SELECT count(*),count(*) FILTER(WHERE node_id='n' AND agent_id='n' AND kind IN('security.check','egress_guard.status')),(SELECT count(*) FROM audit_log) FROM agent_tasks WHERE id<>'old'`).Scan(&total, &valid, &audit); err != nil || total != 2 || valid != 2 || audit != 3 {
		t.Fatal(err, total, valid, audit)
	}
	if b := call("GET", "security/egress/status", "", 200); !strings.Contains(b, `"status":"pending"`) || strings.Contains(b, `"live":true`) {
		t.Fatal(b)
	}
	fixtureSQL(t, db, `UPDATE agent_tasks SET status='succeeded',finished_at=now(),
 result_json=jsonb_build_object('status','applied','backend','nft','checked_at',now(),'applied_rules',payload_json->'rules','desired_hash',payload_json->'hash','applied_hash',payload_json->'hash') WHERE kind='egress_guard.status'`)
	if b := call("GET", "security/egress/status", "", 200); !strings.Contains(b, `"live":true`) {
		t.Fatal(b)
	}
	fixtureSQL(t, db, `UPDATE agent_tasks SET result_json=result_json||'{"applied_rules":[]}' WHERE kind='egress_guard.status'`)
	if b := call("GET", "security/egress/status", "", 200); !strings.Contains(b, `"status":"invalid"`) {
		t.Fatal(b)
	}
}
