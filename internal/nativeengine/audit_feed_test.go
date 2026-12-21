package nativeengine

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestAuditFeedFilter(t *testing.T) {
	for _, raw := range []string{
		"project_id=", "project_id=%20p", "project_id=a&project_id=b", "project_id=%00", "project_id=%ff",
		"project_id=a%09b", "project_id=a%7fb", "project_id=" + strings.Repeat("x", 257),
		"before_id=-1", "before_id=0", "before_id=9223372036854775808", "limit=0", "limit=101",
		"outcome=other", "q=" + strings.Repeat("я", 129), "q=%00", "q=%1f", "q=%ff", "q=abc&action_alias=", "q=x&action_alias=" + strings.Repeat("x", 129),
		"q=abc" + strings.Repeat("&action_alias=demo", 65)} {
		q, _ := url.ParseQuery(raw)
		if _, ok := parseJournalFilter(q); ok {
			t.Errorf("accepted %q", raw)
		}
	}
	if f, ok := parseJournalFilter(url.Values{"action_alias": {"test"}}); !ok || len(f.aliases) != 0 || f.limit != 25 {
		t.Fatal("unexpected defaults")
	}
}

func TestAuditFeedPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("admins admin_projects admin_totp sessions") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(fmt.Sprintf(`INSERT INTO admins(id,username,permissions) VALUES('u','reader','["audit.view"]');
 INSERT INTO sessions(id,admin_id,token_hash,expires_at) VALUES ('s','u','%x',now()+interval '1 hour');
 INSERT INTO admin_projects(admin_id,project_id) VALUES('u','p');
 INSERT INTO audit_log(id,actor_type,actor_id,action,resource_id,resource_type,status,metadata_json) VALUES
 (101,'admin','guest','node.view','a_b','node','ok','{"project_id":"p"}'),
 (102,'admin','guest','node.edit','aXb','node','denied','{"project_id":"p"}'),
 (103,'admin','guest','node.edit','other','node','success','{"project_id":"other"}'),
 (104,'admin','guest','admin.edit','admin','admin','ok','{}'),
 (105,'admin','owner','node.offline','a%%b','node','pending','{"project_id":"p"}'),
 (106,'admin','reader','node.edit','n6','node','success','{"project_id":"p","private":"hidden-detail"}');
 UPDATE audit_log SET summary='Смена имени',resource_name='Нидерланды', path='/private-url', ip='hidden-address',method='PATCH' WHERE id=106`, sha256.Sum256([]byte("test-session"))))
	api := NewAPIPlane(db, nil)
	call := func(query string, want int) string {
		t.Helper()
		req := httptest.NewRequest("GET", "https://panel.example.org/api/v1/audit-log?"+query, nil)
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "test-session"})
		w := httptest.NewRecorder()
		if !api.Handle(w, req) || w.Code != want || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("audit %s got %d want %d", query, w.Code, want)
		}
		return w.Body.String()
	}
	page := func(query string, want ...int64) string {
		t.Helper()
		raw := call("view=feed&"+query, 200)
		var p journalPage
		if err := json.Unmarshal([]byte(raw), &p); err != nil || p.Entries == nil || p.HasMore != (p.NextBefore != "") {
			t.Fatalf("invalid page %v", err)
		}
		params, _ := url.ParseQuery(query)
		if p.ProjectID != params.Get("project_id") {
			t.Fatal("missing filter confirmation")
		}
		var ids []int64
		for _, e := range p.Entries {
			if p.ProjectID != "" && e.ProjectID != p.ProjectID {
				t.Fatal("different project", e.ID)
			}
			ids = append(ids, e.ID)
		}
		if !reflect.DeepEqual(ids, want) {
			t.Fatalf("%s got %v want %v", query, ids, want)
		}
		for _, key := range []string{`"items":`, `"total":`, "hidden-detail", "private-url", "hidden-address", `"method":`} {
			if strings.Contains(raw, key) {
				t.Fatalf("unnecessary field %s", key)
			}
		}
		return p.NextBefore
	}
	if p := page("limit=2", 106, 105); p != "105" {
		t.Fatal("cursor", p)
	}
	exec(`INSERT INTO audit_log(id,actor_type,actor_id,action,status,metadata_json) VALUES (107,'admin','owner','other','failed','{"project_id":"p"}')`)
	if p := page("limit=2&before_id=105", 102, 101); p != "" {
		t.Fatal("final page", p)
	}
	page("project_id=p&outcome=failed", 107, 102)
	page("project_id=other&q=missing&action_alias=node.edit")
	page("outcome=failed", 107, 102)
	page("outcome=unknown", 105)
	page("outcome=ok", 106, 101)
	page("q=a_b", 101)
	page("q=%25", 105)
	page("q="+url.QueryEscape("нидерланды"), 106)
	page("q="+url.QueryEscape("СМЕНА"), 106)
	page("q=missing&action_alias=node.edit&action_alias=admin.edit", 106, 102)
	page("outcome=failed&q=missing&action_alias=node.edit", 102)
	page("q=private-url")
	page("q=" + url.QueryEscape("editСмена")) // cannot span action and summary
	call("view=feed&limit=-1", 400)
	// A pre-upgrade client retains its old response shape.
	raw := call("limit=2&offset=1", 200)
	if !strings.Contains(raw, `"items":`) || !strings.Contains(raw, `"total":5`) {
		t.Fatal("changed legacy contract")
	}
	exec("DELETE FROM admin_projects WHERE admin_id='u'")
	page("q=missing&action_alias=node.edit")
	exec("UPDATE admins SET global_projects=true WHERE id='u'")
	page("outcome=ok", 106, 104, 103, 101)
	page("project_id=other", 103)
	page("project_id=p&limit=2&before_id=106", 105, 102)
	page("project_id=p&outcome=ok", 106, 101)
	exec(`INSERT INTO audit_log(id,actor_type,actor_id,action,resource_name) VALUES (9223372036854775807,'admin','owner','node.view','Ёлка')`)
	if p := page("limit=1", 9223372036854775807); p != "9223372036854775807" {
		t.Fatal("cursor lost precision", p)
	}
	page("q="+url.QueryEscape("ёлка"), 9223372036854775807)
	// Exercise the pre-17 fallback on newer PostgreSQL too.
	api = NewAPIPlane(db, nil)
	api.journalOnce.Do(func() {})
	page("q="+url.QueryEscape("ёлка"), 9223372036854775807)
	page("q="+url.QueryEscape("нидерланды"), 106)
	exec("UPDATE admins SET permissions='[]' WHERE id='u'")
	call("view=feed", 403)
	exec("DELETE FROM sessions")
	call("view=feed", 401)
}
