package nativeengine

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func abuseEventsFixture(t *testing.T) agentModeFixture {
	t.Helper()
	f := newAgentModeFixture(t)
	f.exec(`CREATE TABLE projects (LIKE public.projects INCLUDING ALL);
    CREATE TABLE connection_bundles (LIKE public.connection_bundles INCLUDING ALL);
    INSERT INTO projects(id,name) VALUES ('p','Selected'),('q','Other');
    INSERT INTO connection_bundles(id,project_id,name) VALUES ('flow','p','Main'),('foreign','q','Other');
    UPDATE admins SET permissions='["abuse.view"]';
    INSERT INTO abuse_incidents(id,node_id,connection_unit_id) VALUES
      ('inc1','n',NULL),('inc2',NULL,'flow'),('mixed','n','foreign'),('outside','other',NULL),('legacy',NULL,NULL);
    UPDATE abuse_incidents SET title='TCP',trigger_type='connection_count',
      evidence_json='{"value":18,"threshold":15}',suggested_actions_json='["suggestion"]',
      executed_actions_json='["execution"]',notes_json='["note"]' WHERE id='inc1';
    INSERT INTO abuse_signals(id,source,node_id,connection_unit_id,signal_type,metric_json,threshold_json,incident_id)
      SELECT row_number() OVER (ORDER BY id),'axottle-abuse',node_id,connection_unit_id,'connection_count',
        '{"value":18}','{"threshold":15}',id FROM abuse_incidents`)
	return f
}

func abuseEventsRequest(f agentModeFixture, project, path, body string, want int) map[string]any {
	f.Helper()
	method := "GET"
	if body != "" {
		method = "POST"
	}
	r := httptest.NewRequest(method, "/api/v1/abuse/"+path, strings.NewReader(body))
	r.Header.Set(nativeSessionHeader, "mode-session")
	r.Header.Set("X-Axottle-Project", project)
	w := httptest.NewRecorder()
	if !f.Handle(w, r) || w.Code != want {
		f.Fatalf("%s %s in %s: got %d, want %d, %s", method, path, project, w.Code, want, w.Body.String())
	}
	var response map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		f.Fatal(err)
	}
	return response
}

func TestAbuseEventsListsPostgres(t *testing.T) {
	f := abuseEventsFixture(t)
	get := func(path string) map[string]any {
		t.Helper()
		return abuseEventsRequest(f, "p", path, "", 200)
	}
	for _, name := range []string{"incidents", "signals"} {
		legacy := get(name)
		if len(legacy) != 4 || !reflect.DeepEqual(legacy[name], legacy["items"]) || !reflect.DeepEqual(legacy, get(name+"?view=other")) {
			t.Fatalf("default list changed: %v", legacy)
		}
		compact := get(name + "?view=items")
		if len(compact) != 4 || compact["project"] != "p" || compact["can_manage"] != false || compact["total"] != float64(2) {
			t.Fatalf("unexpected compact envelope: %v", compact)
		}
		items := compact["items"].([]any)
		if len(items) != 2 {
			t.Fatal("wrong project scope", items)
		}
		first, second := items[0].(map[string]any), items[1].(map[string]any)
		if name == "incidents" {
			if first["id"] != "inc2" || second["id"] != "inc1" || second["node_name"] != "Node" ||
				second["evidence"].(map[string]any)["value"] != float64(18) {
				t.Fatal("wrong order or incident data", items)
			}
			detail := get("incidents/inc1")
			if !reflect.DeepEqual(detail, legacy["items"].([]any)[1]) {
				t.Fatal("single incident must retain full details", detail)
			}
			for _, field := range []string{"notes", "suggested_actions", "executed_actions"} {
				if _, ok := second[field]; ok || len(detail[field].([]any)) != 1 {
					t.Fatal("wrong history fields", field, second, detail)
				}
				delete(detail, field)
			}
			if !reflect.DeepEqual(detail, second) {
				t.Fatal("needed incident fields missing", second)
			}
			if compact := get("incidents/inc1?view=items"); !reflect.DeepEqual(compact["item"], second) {
				t.Fatal("detail and list item differ", compact, second)
			}
		} else if first["incident_id"] != "inc2" || second["incident_id"] != "inc1" ||
			!reflect.DeepEqual(legacy["items"], items) || second["threshold"].(map[string]any)["threshold"] != float64(15) {
			t.Fatal("wrong order or signal data", items)
		}
		empty := get(name + "?view=items&node_id=other")
		if empty["total"] != float64(0) || !reflect.DeepEqual(empty["items"], []any{}) {
			t.Fatal("foreign node should return an empty array", empty)
		}
		if get(name + "?view=items&node=n")["total"] != float64(1) {
			t.Fatal("node filter", name)
		}
		abuseEventsRequest(f, "q", name+"?view=items", "", 403)
		abuseEventsRequest(f, "p", name+"?project_id=q&view=items", "", 403)
	}
	f.exec(`UPDATE admins SET permissions='["settings.manage"]'`)
	for _, name := range []string{"incidents", "signals"} {
		abuseEventsRequest(f, "p", name+"?view=items", "", 403)
	}
}

func TestAbuseEventsLimitPostgres(t *testing.T) {
	f := abuseEventsFixture(t)
	f.exec(`INSERT INTO abuse_incidents(id,node_id,opened_at)
    SELECT 'item'||lpad(n::text,3,'0'),'n',now()+interval '1 minute' FROM generate_series(1,101)n;
    INSERT INTO abuse_signals(id,node_id,source,signal_type,detected_at)
    SELECT n,'n','test','smtp_count',now()+interval '1 minute' FROM generate_series(1001,1101)n`)
	for _, tc := range []struct {
		kind        string
		first, last any
	}{{"incidents", "item101", "item002"}, {"signals", float64(1101), float64(1002)}} {
		result := abuseEventsRequest(f, "p", tc.kind+"?view=items", "", 200)
		items := result["items"].([]any)
		legacy := abuseEventsRequest(f, "p", tc.kind, "", 200)
		full, err := json.Marshal(legacy)
		if err != nil {
			t.Fatal(err)
		}
		compact, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s 100 rows, JSON bytes before compression: legacy=%d compact=%d", tc.kind, len(full), len(compact))
		if len(compact) >= len(full) {
			t.Fatalf("%s: compact list should reduce payload", tc.kind)
		}
		if result["total"] != float64(103) || len(items) != 100 ||
			items[0].(map[string]any)["id"] != tc.first || items[99].(map[string]any)["id"] != tc.last {
			t.Fatalf("%s: unstable page or incorrect count, total=%v size=%d", tc.kind, result["total"], len(items))
		}
	}
}

func TestAbuseEventsDecisionPostgres(t *testing.T) {
	f := abuseEventsFixture(t)
	const body = `{"reason":"  Плановые работы  ","status":"false_positive"}`
	closeCase := func(id, reason string, want int) map[string]any {
		t.Helper()
		return abuseEventsRequest(f, "p", "incidents/"+id+"/close", reason, want)
	}
	closeCase("inc1", body, 403)
	f.exec(`UPDATE admins SET permissions='["abuse.manage"]'`)
	for _, id := range []string{"mixed", "outside", "legacy"} {
		closeCase(id, body, 404)
	}
	closeCase("inc1", `{"status":"open"}`, 400)
	closeCase("inc1", `{"status":"resolved","reason":"bad\u0000text"}`, 400)
	f.exec(`ALTER TABLE audit_log ADD CONSTRAINT fail_decision CHECK (action<>'abuse.incident.closed')`)
	closeCase("inc1", body, 503)
	f.check(`SELECT bool_and(status='open' AND resolved_at IS NULL) FROM abuse_incidents`)
	f.check(`SELECT NOT EXISTS(SELECT FROM abuse_incident_events)`)
	f.exec(`ALTER TABLE audit_log DROP CONSTRAINT fail_decision`)
	saved := closeCase("inc1", body, 200)
	if saved["ok"] != true || saved["id"] != "inc1" || saved["status"] != "false_positive" {
		t.Fatal(saved)
	}
	closeCase("inc1", `{"status":"resolved","reason":"duplicate"}`, 404)
	f.check(`SELECT count(*)=1 AND bool_and(incident_id='inc1' AND actor='alice' AND event_type='false_positive'
    AND message='Плановые работы') FROM abuse_incident_events`)
	f.check(`SELECT count(*)=1 AND bool_and(actor_id='alice' AND resource_id='inc1' AND status='ok'
    AND metadata_json->>'project_id'='p' AND metadata_json->>'resolution'='false_positive')
    FROM audit_log WHERE action='abuse.incident.closed'`)
	cases := abuseEventsRequest(f, "p", "incidents?view=items&status=false_positive", "", 200)
	if cases["can_manage"] != true || cases["total"] != float64(1) {
		t.Fatal(cases)
	}
	closed := cases["items"].([]any)[0].(map[string]any)
	if closed["closed_by"] != "alice" || closed["closed_reason"] != "Плановые работы" ||
		closed["resolved_at"] == nil || closed["status"] != "false_positive" {
		t.Fatal(closed)
	}
	f.exec(`UPDATE admins SET permissions='["abuse.view"]'`)
	closeCase("inc2", body, 403)
	f.check(`SELECT status='open' FROM abuse_incidents WHERE id='inc2'`)
	f.exec(`UPDATE admins SET permissions='["abuse.manage"]'`)
	resolved := closeCase("inc2", `{"status":"resolved","reason":"Проверка завершена"}`, 200)
	if resolved["ok"] != true || resolved["status"] != "resolved" {
		t.Fatal(resolved)
	}
	closeCase("inc2", body, 404)
	f.check(`SELECT status='resolved' AND resolved_at IS NOT NULL AND closed_by='alice'
		AND closed_reason='Проверка завершена' FROM abuse_incidents WHERE id='inc2'`)
	f.check(`SELECT count(*)=1 AND bool_and(actor='alice' AND event_type='resolved'
		AND message='Проверка завершена') FROM abuse_incident_events WHERE incident_id='inc2'`)
	f.check(`SELECT count(*)=1 AND bool_and(actor_id='alice' AND metadata_json->>'project_id'='p'
		AND metadata_json->>'resolution'='resolved') FROM audit_log
		WHERE action='abuse.incident.closed' AND resource_id='inc2'`)
}
