package coreapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

const projectAPI = "/api/v1/projects"

func TestProjectWorkspaceDirectoryDB(t *testing.T) {
	p := openNativePanel(t)
	exec := func(query string) {
		t.Helper()
		if _, err := p.db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO projects(id,name) VALUES ('pa','A'),('pb','B');
 CREATE TABLE nodes(project_id text, status text, management_mode text);
 INSERT INTO nodes VALUES ('pa','active','agentless'), ('pa','active','axottle_managed'),
 ('pa','removed','agentless'), ('pb','active','agentless');
 CREATE TABLE remnawave_connections(id text, name text, project_id text, api_url text, status text,created_at timestamptz);
 INSERT INTO remnawave_connections VALUES ('c2','Other','pa','https://other.invalid','unknown',now()),
 ('c1','First','pa','https://first.invalid','connected',now()), ('c3','Third','pb','https://third.invalid','unknown',now());`)
	w := call(p.http, "POST", "/api/v1/auth/accounts", `{"username":"member","password":"workspace-test","project_ids":["pa"],"permissions":["settings.manage"]}`, p.owner, "")
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body)
	}
	token := panelLogin(t, p.http, `{"username":"member","password":"workspace-test"}`)
	read := func(suffix string) map[string]any {
		t.Helper()
		r := call(p.http, "GET", projectAPI+suffix, "", token, "")
		var data map[string]any
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &data) != nil {
			t.Fatal(r.Code, r.Body)
		}
		if suffix == "" {
			list, ok := data["projects"].([]any)
			if !ok || len(list) != 1 {
				t.Fatal(data)
			}
			data = list[0].(map[string]any)
		}
		if data["id"] != "pa" || data["versioned"] != true {
			t.Error("wrong project", data)
		}
		return data
	}
	for _, suffix := range []string{"", "/pa"} {
		data := read(suffix)
		for _, key := range []string{"connection", "connection_id", "node_count", "agentless_count"} {
			if _, ok := data[key]; ok {
				t.Errorf("%s unexpected %s without corresponding grant", suffix, key)
			}
		}
	}
	if r := call(p.http, "GET", projectAPI+"/pb", "", token, ""); r.Code != 403 {
		t.Error("other project", r.Code)
	}
	if r := call(p.http, "POST", projectAPI, `{"name":"C"}`, token, ""); r.Code != 403 {
		t.Error("non-owner creation", r.Code)
	}
	if r := call(p.http, "PATCH", projectAPI+"/pb", `{"name":"C"}`, token, ""); r.Code != 403 {
		t.Error("other project edit", r.Code)
	}
	if r := call(p.http, "PATCH", projectAPI+"/pa", `{"description":"local"}`, token, ""); r.Code != 200 || strings.Contains(r.Body.String(), "first.invalid") {
		t.Error("scoped edit", r.Code, r.Body)
	}
	exec(`UPDATE admins SET permissions='["nodes.view","remnawave.view"]' WHERE username='member'`)
	for _, suffix := range []string{"", "/pa"} {
		data := read(suffix)
		if data["connection_id"] != "c1" || data["node_count"] != float64(2) || data["agentless_count"] != float64(1) {
			t.Error("project facts", data)
		}
	}
	if r := call(p.http, "PATCH", projectAPI+"/pa", `{"name":"C"}`, token, ""); r.Code != 403 {
		t.Error("read-only update", r.Code)
	}
	exec("DELETE FROM admin_projects WHERE project_id='pa'")
	if r := call(p.http, "GET", projectAPI, "", token, ""); r.Code != 200 || !strings.Contains(r.Body.String(), `"projects":[]`) {
		t.Error("revoked membership", r.Code, r.Body)
	}
}

func TestProjectWorkspaceRevisionDB(t *testing.T) {
	p := openNativePanel(t)
	create := call(p.http, "POST", projectAPI, `{"name":" Первый ","description":" Сеть "}`, p.owner, "")
	var first struct {
		ID, Name, Description string
		Updated               string `json:"updated_at"`
		Versioned             bool
	}
	if create.Code != 200 || json.Unmarshal(create.Body.Bytes(), &first) != nil || first.ID == "" || first.Name != "Первый" || first.Description != "Сеть" || first.Updated == "" || !first.Versioned {
		t.Fatal("create", create.Code, create.Body)
	}
	path := projectAPI + "/" + first.ID
	write := func(body string, status int) {
		t.Helper()
		if w := call(p.http, "PATCH", path, body, p.owner, ""); w.Code != status {
			t.Fatalf("expected %d, got %d %s", status, w.Code, w.Body)
		}
	}
	for _, bad := range []string{`{}`, `{"name":" "}`, `{"name":23}`, `{"name":"A","expected_updated_at":null}`, `{"name":"A","expected_updated_at":"no-time"}`,
		`{"description":"a\u0000b"}`, `{"name":"` + strings.Repeat("ё", 121) + `"}`, `{"description":"` + strings.Repeat("я", 2001) + `"}`} {
		write(bad, 400)
	}
	write(`{"name":"Первый"}`, 200)
	// Both requests use the same original timestamp, including microseconds.
	results := make(chan int, 2)
	for _, name := range []string{"Запад", "Восток"} {
		go func() {
			body := fmt.Sprintf(`{"name":%q,"expected_updated_at":%q}`, name, first.Updated)
			results <- call(p.http, "PATCH", path, body, p.owner, "").Code
		}()
	}
	codes := []int{<-results, <-results}
	slices.Sort(codes)
	if codes[0] != 200 || codes[1] != 409 {
		t.Fatalf("concurrent saves: %v", codes)
	}
	var name, desc string
	var updated time.Time
	if err := p.db.QueryRow("SELECT name,description,updated_at FROM projects WHERE id=$1", first.ID).Scan(&name, &desc, &updated); err != nil || (name != "Запад" && name != "Восток") || desc != "Сеть" {
		t.Fatal(name, desc, err)
	}
	before, err := time.Parse(time.RFC3339Nano, first.Updated)
	if err != nil || !updated.After(before) {
		t.Fatal("timestamp did not advance", updated, before)
	}
	write(fmt.Sprintf(`{"description":"overwrite","expected_updated_at":%q}`, first.Updated), 409)
	var actions string
	if err := p.db.QueryRow(`SELECT string_agg(action,',' ORDER BY id) FROM audit_log
  WHERE resource_type='project' AND resource_id=$1 AND metadata_json->>'project_id'=$1
  AND actor_id='owner' AND status='ok'`, first.ID).Scan(&actions); err != nil || actions != "project.created,project.updated" {
		t.Fatal(actions, err)
	}
	// Older clients can send partial changes without a revision.
	write(`{"description":" "}`, 200)
	if _, err := p.db.Exec(`ALTER TABLE audit_log ADD CONSTRAINT block_projects CHECK(resource_type <> 'project') NOT VALID`); err != nil {
		t.Fatal(err)
	}
	write(`{"name":"Rollback"}`, 503)
	if w := call(p.http, "POST", projectAPI, `{"name":"Rollback"}`, p.owner, ""); w.Code != 503 {
		t.Fatal(w.Code)
	}
	var count int
	if err := p.db.QueryRow(`SELECT count(*) FROM projects WHERE name=$1 AND description=''`, name).Scan(&count); err != nil || count != 1 {
		t.Fatal("rollback update", count, err)
	}
	if err := p.db.QueryRow("SELECT count(*) FROM projects").Scan(&count); err != nil || count != 1 {
		t.Fatal("rollback creation", count, err)
	}
}

type projectBody func([]byte) (int, error)

func (f projectBody) Read(buf []byte) (int, error) { return f(buf) }

func TestProjectWorkspaceRevokedDB(t *testing.T) {
	p := openNativePanel(t)
	if _, err := p.db.Exec(`INSERT INTO projects(id,name) VALUES ('pa','Original')`); err != nil {
		t.Fatal(err)
	}
	w := call(p.http, "POST", "/api/v1/auth/accounts", `{"username":"editor","password":"workspace-test","project_ids":["pa"],"permissions":["settings.manage"]}`, p.owner, "")
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body)
	}
	token := panelLogin(t, p.http, `{"username":"editor","password":"workspace-test"}`)
	// Change access while the form body is still arriving, before the write.
	r := httptest.NewRequest(http.MethodPatch, "http://core.example"+projectAPI+"/pa", projectBody(func(buf []byte) (int, error) {
		if _, err := p.db.Exec("DELETE FROM admin_projects WHERE project_id='pa'"); err != nil {
			t.Fatal(err)
		}
		return copy(buf, `{"name":"Changed"}`), io.EOF
	}))
	r.Header.Set("Authorization", "Bearer "+token)
	res := httptest.NewRecorder()
	p.http.ServeHTTP(res, r)
	if res.Code != 403 {
		t.Fatal(res.Code)
	}
	var name string
	if err := p.db.QueryRow("SELECT name FROM projects WHERE id='pa'").Scan(&name); err != nil || name != "Original" {
		t.Fatal(name, err)
	}
}
