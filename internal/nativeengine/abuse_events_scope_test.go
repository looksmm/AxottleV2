package nativeengine

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Pause the handler after its initial authorization. Only this fixture's
// private schema is locked. The transaction releases the lock and publishes
// the concurrent change together.
func afterAbuseWait(f agentModeFixture, lock, change, path, body string) *httptest.ResponseRecorder {
	f.Helper()
	return afterPanelWait(f, lock, change, "abuse/"+path, body)
}

func afterPanelWait(f agentModeFixture, lock, change, path, body string) *httptest.ResponseRecorder {
	f.Helper()
	ctx, cancel := context.WithTimeout(f.Context(), 8*time.Second)
	defer cancel()
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		f.Fatal(err)
	}
	defer tx.Rollback()
	var pid int
	if err = tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		f.Fatal(err)
	}
	if _, err = tx.ExecContext(ctx, lock); err != nil {
		f.Fatal(err)
	}
	method := "GET"
	if body != "" {
		method = "POST"
	}
	r := httptest.NewRequestWithContext(ctx, method, "/api/v1/"+path, strings.NewReader(body))
	r.Header.Set(nativeSessionHeader, "mode-session")
	r.Header.Set("X-Axottle-Project", "p")
	w := httptest.NewRecorder()
	done := make(chan bool, 1)
	go func() { done <- f.Handle(w, r) }()
	for {
		var blocked bool
		if err = f.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM pg_stat_activity
 WHERE datname=current_database() AND $1=ANY(pg_blocking_pids(pid)))`, pid).Scan(&blocked); err != nil {
			f.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case <-done:
			f.Fatalf("request did not acquire expected lock, got %d %s", w.Code, w.Body)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if _, err = tx.ExecContext(ctx, change); err != nil {
		f.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		f.Fatal(err)
	}
	if !<-done {
		f.Fatal("handler unavailable")
	}
	return w
}

func TestAbuseEventsDecisionWaitPostgres(t *testing.T) {
	const decision = `{"status":"resolved","reason":"test reason"}`
	for _, tc := range []struct {
		name, id, change string
		want             int
	}{
		{"revoked permission", "inc1", `UPDATE admins SET permissions='["abuse.view"]'`, 403},
		{"revoked session", "inc1", "DELETE FROM sessions", 403},
		{"project removed", "inc1", "DELETE FROM admin_projects", 403},
		{"node moved", "inc1", "UPDATE nodes SET project_id='q' WHERE id='n'", 404},
		{"flow moved", "inc2", "UPDATE connection_bundles SET project_id='q' WHERE id='flow'", 404},
		{"username changed", "inc1", "UPDATE admins SET username='renamed'", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := abuseEventsFixture(t)
			f.exec(`UPDATE admins SET permissions='["abuse.manage"]'`)
			w := afterAbuseWait(f, "SELECT FROM abuse_incidents WHERE id='"+tc.id+"' FOR UPDATE", tc.change, "incidents/"+tc.id+"/close", decision)
			if w.Code != tc.want {
				t.Errorf("want %d got %d %s", tc.want, w.Code, w.Body)
			}
			if tc.want != 200 {
				f.check("SELECT bool_and(status='open' AND resolved_at IS NULL) FROM abuse_incidents")
				f.check("SELECT NOT EXISTS(SELECT FROM abuse_incident_events)")
				f.check("SELECT NOT EXISTS(SELECT FROM audit_log WHERE action='abuse.incident.closed')")
				return
			}
			f.check("SELECT closed_by='renamed' AND closed_reason='test reason' FROM abuse_incidents WHERE id='inc1'")
			f.check("SELECT count(*)=1 AND bool_and(actor='renamed') FROM abuse_incident_events")
			f.check("SELECT count(*)=1 AND bool_and(actor_id='renamed' AND metadata_json->>'project_id'='p') FROM audit_log WHERE action='abuse.incident.closed'")
		})
	}
}

func TestAbuseEventsReadWaitPostgres(t *testing.T) {
	for _, tc := range []struct{ path, table string }{
		{"incidents/inc1", "abuse_incidents"},
		{"incidents/inc1?view=items", "abuse_incidents"},
		{"incidents?view=items", "abuse_incidents"},
		{"signals?view=items", "abuse_signals"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			f := abuseEventsFixture(t)
			w := afterAbuseWait(f, "LOCK TABLE "+tc.table+" IN ACCESS EXCLUSIVE MODE", "DELETE FROM admin_projects", tc.path, "")
			if w.Code != 403 || strings.Contains(w.Body.String(), "inc1") {
				t.Fatalf("expected 403 without incident data, got %d", w.Code)
			}
		})
	}
}

func TestAbuseEventsResourceWaitPostgres(t *testing.T) {
	for _, tc := range []struct{ id, resource string }{
		{"inc1", "nodes WHERE id='n'"},
		{"inc2", "connection_bundles WHERE id='flow'"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			f := abuseEventsFixture(t)
			f.exec(`UPDATE admins SET permissions='["abuse.manage"]'`)
			w := afterAbuseWait(f, "SELECT FROM "+tc.resource+" FOR UPDATE",
				"DELETE FROM admin_projects", "incidents/"+tc.id+"/resolve", "{}")
			if w.Code != 403 {
				t.Fatalf("want 403 after losing access, got %d", w.Code)
			}
			f.check("SELECT bool_and(status='open') FROM abuse_incidents")
			f.check("SELECT NOT EXISTS(SELECT FROM abuse_incident_events)")
			f.check("SELECT NOT EXISTS(SELECT FROM audit_log)")
		})
	}
}

func TestAbuseEventsSignalLinkPostgres(t *testing.T) {
	f := abuseEventsFixture(t)
	for _, link := range []string{"outside", "mixed", "legacy", "missing", "inc2"} {
		f.exec("UPDATE abuse_signals SET incident_id='" + link + "' WHERE node_id='n' AND connection_unit_id IS NULL")
		for _, path := range []string{"signals?node_id=n", "signals?node_id=n&view=items"} {
			list := abuseEventsRequest(f, "p", path, "", 200)
			rows := list["items"].([]any)
			if len(rows) != 1 {
				t.Fatal("local signal unavailable")
			}
			want := ""
			if link == "inc2" {
				want = link
			}
			if actual := rows[0].(map[string]any)["incident_id"]; actual != want {
				t.Errorf("%s exposes %q, want %q", path, actual, want)
			}
		}
		if link != "inc2" {
			for _, suffix := range []string{"", "?view=items"} {
				abuseEventsRequest(f, "p", "incidents/"+link+suffix, "", 404)
			}
		}
	}
}

func TestAbuseEventsDetailPostgres(t *testing.T) {
	f := abuseEventsFixture(t)
	const path = "incidents/inc1?view=items"
	plain := abuseEventsRequest(f, "p", "incidents/inc1", "", 200)
	for _, manage := range []bool{false, true} {
		if manage {
			f.exec(`UPDATE admins SET permissions='["abuse.manage"]'`)
		}
		out := abuseEventsRequest(f, "p", path, "", 200)
		item, ok := out["item"].(map[string]any)
		if !ok || out["project"] != "p" || out["can_manage"] != manage || item["id"] != "inc1" {
			t.Fatal(out)
		}
		for _, key := range []string{"notes", "suggested_actions", "executed_actions"} {
			if item[key] != nil || plain[key] == nil {
				t.Errorf("unexpected field %s", key)
			}
		}
	}
	abuseEventsRequest(f, "q", path, "", 403)
	f.exec(`UPDATE admins SET permissions='["settings.manage"]'`)
	abuseEventsRequest(f, "p", path, "", 403)
	f.exec(`UPDATE admins SET permissions='["abuse.view"]',global_projects=true`)
	doc := abuseEventsRequest(f, "q", "incidents/outside?view=items", "", 200)
	raw, _ := json.Marshal(doc)
	if doc["project"] != "q" || strings.Contains(string(raw), "inc1") {
		t.Fatal(doc)
	}
}

func TestAbuseEventsReadScopePostgres(t *testing.T) {
	for _, tc := range []struct {
		name, lock, change, path string
		want                     int
	}{
		{"node moved", "abuse_incidents", "UPDATE nodes SET project_id='q' WHERE id='n'", "incidents/inc1?view=items", 404},
		{"flow moved", "abuse_incidents", "UPDATE connection_bundles SET project_id='q' WHERE id='flow'", "incidents/inc2?view=items", 404},
		{"revoked management", "abuse_incidents", `UPDATE admins SET permissions='["abuse.view"]'`, "incidents/inc1?view=items", 200},
		{"revoked list management", "abuse_signals", `UPDATE admins SET permissions='["abuse.view"]'`, "signals?view=items", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := abuseEventsFixture(t)
			f.exec(`UPDATE admins SET permissions='["abuse.manage"]'`)
			w := afterAbuseWait(f, "LOCK TABLE "+tc.lock+" IN ACCESS EXCLUSIVE MODE", tc.change, tc.path, "")
			if w.Code != tc.want {
				t.Fatalf("expected %d, got %d", tc.want, w.Code)
			}
			if tc.want == 200 {
				var doc map[string]any
				if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil || doc["can_manage"] != false || doc["project"] != "p" {
					t.Fatal("management still allowed", doc, err)
				}
			}
		})
	}
}

func TestAbuseEventsLegacyPostgres(t *testing.T) {
	f := abuseEventsFixture(t)
	f.exec("DELETE FROM projects WHERE id='q'")
	const detail = "incidents/legacy?view=items"
	abuseEventsRequest(f, "p", detail, "", 404)
	f.exec("UPDATE admins SET global_projects=true")
	if doc := abuseEventsRequest(f, "p", detail, "", 200); doc["item"].(map[string]any)["id"] != "legacy" || doc["can_manage"] != false {
		t.Fatal(doc)
	}
	w := afterAbuseWait(f, "LOCK TABLE abuse_incidents IN ACCESS EXCLUSIVE MODE", "UPDATE admins SET global_projects=false", detail, "")
	if w.Code != 403 || strings.Contains(w.Body.String(), "legacy") {
		t.Fatalf("read global incident after revocation, got %d", w.Code)
	}
	f.exec(`UPDATE admins SET global_projects=true,permissions='["abuse.manage"]'`)
	abuseEventsRequest(f, "p", "incidents/legacy/dismiss", "{}", 200)
	f.check("SELECT status='false_positive' AND closed_by='alice' FROM abuse_incidents WHERE id='legacy'")
}

func TestAbuseEventsConcurrentDecisionPostgres(t *testing.T) {
	f := abuseEventsFixture(t)
	f.exec(`UPDATE admins SET permissions='["abuse.manage"]'`)
	const calls = 4
	start := make(chan struct{})
	result := make(chan int, calls)
	for range calls {
		go func() {
			<-start
			r := httptest.NewRequest("POST", "/api/v1/abuse/incidents/inc1/close", strings.NewReader(`{"status":"resolved","reason":"done"}`))
			r.Header.Set(nativeSessionHeader, "mode-session")
			r.Header.Set("X-Axottle-Project", "p")
			w := httptest.NewRecorder()
			f.Handle(w, r)
			result <- w.Code
		}()
	}
	close(start)
	var successes int
	for range calls {
		switch code := <-result; code {
		case 200:
			successes++
		case 404:
		default:
			t.Errorf("unexpected status %d", code)
		}
	}
	if successes != 1 {
		t.Errorf("%d decisions saved", successes)
	}
	f.check(`SELECT count(*)=1 AND bool_and(i.resolved_at=e.at AND e.at=a.created_at AND e.actor=a.actor_id
 AND e.message=i.closed_reason AND e.event_type=i.status AND a.metadata_json->>'resolution'=i.status)
 FROM abuse_incidents i JOIN abuse_incident_events e ON e.incident_id=i.id
 JOIN audit_log a ON a.resource_id=i.id WHERE i.id='inc1' AND a.action='abuse.incident.closed'`)
}
