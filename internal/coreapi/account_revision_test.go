package coreapi_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

type editorRow struct {
	ID          string
	Name        string `json:"display_name"`
	Revision    string
	Manage      bool     `json:"can_manage"`
	Projects    []string `json:"project_ids"`
	Permissions []string
}

func editorAccount(t *testing.T, w *httptest.ResponseRecorder, status int) editorRow {
	t.Helper()
	var row editorRow
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &row) != nil || row.ID == "" || row.Revision == "" || !row.Manage {
		t.Fatalf("unexpected account response: %d %s", w.Code, w.Body)
	}
	return row
}

func TestAccountRevisionConcurrentDB(t *testing.T) {
	p := openNativePanel(t)
	if _, err := p.db.Exec("INSERT INTO projects(id,name) VALUES ('pa','A'),('pb','B')"); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/auth/accounts"
	a := editorAccount(t, call(p.http, "POST", path, `{"username":"guest","password":"guest-test-password","project_ids":["pa"],"permissions":["nodes.view"]}`, p.owner, ""), 201)
	route := path + "/" + a.ID
	read := func() editorRow { return editorAccount(t, call(p.http, "GET", route, "", p.owner, ""), 200) }
	counts := func(want int) {
		t.Helper()
		var count int
		if err := p.db.QueryRow("SELECT count(*) FROM audit_log WHERE action='auth.account.updated' AND resource_id=$1", a.ID).Scan(&count); err != nil || count != want {
			t.Fatalf("expected %d audit records, got %d: %v", want, count, err)
		}
	}
	if _, err := p.db.Exec("UPDATE admins SET last_login_at=now() WHERE id=$1", a.ID); err != nil {
		t.Fatal(err)
	}
	if read().Revision != a.Revision {
		t.Fatal("login invalidated the editor")
	}
	for _, rev := range []string{"null", `""`, "false", "[]"} {
		res := call(p.http, "PATCH", route, `{"display_name":"bad","revision":`+rev+`}`, p.owner, "")
		if res.Code != 400 {
			t.Fatalf("invalid revision %s returned %d", rev, res.Code)
		}
	}
	counts(0)
	replies := make(chan *httptest.ResponseRecorder, 2)
	start := make(chan struct{})
	for _, name := range []string{"One", "Two"} {
		go func() {
			<-start
			replies <- call(p.http, "PATCH", route, fmt.Sprintf(`{"revision":%q,"display_name":%q}`, a.Revision, name), p.owner, "")
		}()
	}
	close(start)
	win, conflict := <-replies, <-replies
	if win.Code != 200 {
		win, conflict = conflict, win
	}
	saved := editorAccount(t, win, 200)
	if conflict.Code != 409 || !strings.Contains(conflict.Body.String(), `"code":"account_changed"`) || saved.Revision == a.Revision || saved.Revision != read().Revision {
		t.Fatalf("winning name=%s, other response=%d %s", saved.Name, conflict.Code, conflict.Body)
	}
	counts(1)
	for i, change := range []string{`"project_ids":["pb","pa"]`, `"permissions":["health.view"]`, `"status":"disabled"`} {
		stale := saved.Revision
		saved = editorAccount(t, call(p.app, "PATCH", route, fmt.Sprintf(`{"revision":%q,%s}`, stale, change), p.owner, ""), 200)
		if saved.Revision == stale || saved.Revision != read().Revision {
			t.Fatal("unexpected revision after", change)
		}
		res := call(p.http, "PATCH", route, fmt.Sprintf(`{"revision":%q,"permissions":[],"display_name":"lost"}`, stale), p.owner, "")
		if res.Code != 409 || read().Revision != saved.Revision {
			t.Fatal("stale edit", change, res.Code, res.Body)
		}
		counts(i + 2)
	}
}

func TestAccountRevisionDelegationDB(t *testing.T) {
	p := openNativePanel(t)
	if _, err := p.db.Exec(`INSERT INTO projects(id,name) VALUES ('pa','A'),('pb','B');
 INSERT INTO admins(id,username,permissions,password_hash) SELECT 'manager','manager','["accounts.manage","nodes.view"]',password_hash FROM admins WHERE username='owner';
 INSERT INTO admins(id,username,permissions) VALUES ('local','local','["nodes.view"]'),('shared','shared','["nodes.view"]'),('foreign','foreign','[]'),('senior','senior','["settings.manage"]');
 INSERT INTO admin_projects(admin_id,project_id) VALUES ('manager','pa'),('local','pa'),('shared','pa'),('shared','pb'),('foreign','pb'),('senior','pa')`); err != nil {
		t.Fatal(err)
	}
	token := panelLogin(t, p.http, `{"username":"manager","password":"panel-test-password"}`)
	const path = "/api/v1/auth/accounts"
	res := call(p.http, "GET", path, "", token, "")
	var list struct{ Accounts []editorRow }
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &list) != nil || len(list.Accounts) != 4 {
		t.Fatal(res.Code, res.Body)
	}
	for _, key := range []string{"has_password", "auth_methods", "last_login_at", `"pb"`, "foreign", "password_hash", "global_projects"} {
		if strings.Contains(res.Body.String(), key) {
			t.Fatalf("scoped directory contains %s", key)
		}
	}
	var ownerID string
	if err := p.db.QueryRow("SELECT id FROM admins WHERE is_bootstrap_superuser").Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	if w := call(p.http, "GET", path+"/"+ownerID, "", token, ""); w.Code != 404 {
		t.Fatal("owner should not be listed for a project manager", w.Code)
	}
	var revision string
	for _, row := range list.Accounts {
		editable := row.ID == "local" || row.ID == "manager"
		if row.Manage != editable || (row.Revision != "") != editable {
			t.Fatal("unexpected edit controls", row.ID)
		}
		if editable {
			detail := editorAccount(t, call(p.http, "GET", path+"/"+row.ID, "", token, ""), 200)
			if detail.Revision != row.Revision {
				t.Fatal("list and detail revisions disagree", row.ID)
			}
		}
		if row.ID == "local" {
			revision = row.Revision
		}
	}
	if revision == "" {
		t.Fatal("no local account")
	}
	route := path + "/local"
	if editorAccount(t, call(p.http, "GET", route, "", token, ""), 200).Revision != revision {
		t.Fatal("list and detail revisions disagree")
	}
	for _, step := range []struct {
		change, restore string
		status          int
	}{
		{"DELETE FROM admin_projects WHERE admin_id='manager'", "INSERT INTO admin_projects(admin_id,project_id) VALUES ('manager','pa')", 403},
		{`UPDATE admins SET permissions='["nodes.view"]' WHERE id='manager'`, `UPDATE admins SET permissions='["accounts.manage","nodes.view"]' WHERE id='manager'`, 403},
		{`UPDATE admins SET permissions='["accounts.manage"]' WHERE id='manager'`, `UPDATE admins SET permissions='["accounts.manage","nodes.view"]' WHERE id='manager'`, 403},
		{"INSERT INTO admin_projects(admin_id,project_id) VALUES ('local','pb')", "DELETE FROM admin_projects WHERE admin_id='local' AND project_id='pb'", 404},
		{"DELETE FROM sessions WHERE admin_id='manager'", "", 403},
	} {
		body := strings.NewReader(fmt.Sprintf(`{"revision":%q,"display_name":"not saved"}`, revision))
		changed := false
		r := httptest.NewRequest("PATCH", "http://core.example"+route, requestBodyReader(func(b []byte) (int, error) {
			if !changed {
				if _, err := p.db.Exec(step.change); err != nil {
					t.Fatal(err)
				}
				changed = true
			}
			return body.Read(b)
		}))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-Axottle-Project", "pa")
		w := httptest.NewRecorder()
		p.http.ServeHTTP(w, r)
		if !changed || w.Code != step.status {
			t.Fatalf("access change %s returned %d: %s", step.change, w.Code, w.Body)
		}
		if step.restore != "" {
			if _, err := p.db.Exec(step.restore); err != nil {
				t.Fatal(err)
			}
		}
	}
	var wrote bool
	if err := p.db.QueryRow(`SELECT EXISTS(SELECT FROM admins WHERE display_name='not saved') OR EXISTS(SELECT FROM audit_log WHERE resource_id='local' AND action='auth.account.updated')`).Scan(&wrote); err != nil || wrote {
		t.Fatal("unauthorized edit or audit", err)
	}
}

func TestAccountRevisionAuditRollbackDB(t *testing.T) {
	p := openNativePanel(t)
	if _, err := p.db.Exec("INSERT INTO projects(id,name) VALUES ('pa','A')"); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/auth/accounts"
	const create = `{"username":"guest","password":"guest-test-password","project_ids":["pa"],"permissions":["nodes.view"]}`
	a := editorAccount(t, call(p.http, "POST", path, create, p.owner, ""), 201)
	guest := panelLogin(t, p.http, `{"username":"guest","password":"guest-test-password"}`)
	route := path + "/" + a.ID
	if _, err := p.db.Exec(`CREATE FUNCTION refuse_account_audit() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
  IF NEW.action LIKE 'auth.account.%' THEN RAISE EXCEPTION 'test audit unavailable'; END IF;
  RETURN NEW;
 END $$;
 CREATE TRIGGER reject_account_audit BEFORE INSERT ON audit_log FOR EACH ROW EXECUTE FUNCTION refuse_account_audit()`); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ method, path, body string }{
		{"POST", path, strings.Replace(create, "guest", "second", 1)},
		{"PATCH", route, fmt.Sprintf(`{"revision":%q,"status":"disabled"}`, a.Revision)},
		{"DELETE", route, ""},
	} {
		res := call(p.http, step.method, step.path, step.body, p.owner, "")
		if res.Code != 500 {
			t.Fatal(step.method, res.Code, res.Body)
		}
		if got := call(p.http, "GET", "/api/v1/auth/me", "", guest, ""); got.Code != 200 {
			t.Fatal("session lost during rollback", step.method, got.Code)
		}
		if got := editorAccount(t, call(p.http, "GET", route, "", p.owner, ""), 200); got.Revision != a.Revision {
			t.Fatal("edit persisted", step.method)
		}
	}
	var exists bool
	if err := p.db.QueryRow("SELECT EXISTS(SELECT FROM admins WHERE username='second')").Scan(&exists); err != nil || exists {
		t.Fatal("created despite failed audit", err)
	}
}
