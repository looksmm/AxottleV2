package flowtools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func TestStatusPageProjectAndPublication(t *testing.T) {
	db := engineFixture(t, "nodes agents")
	fixtureSQL(t, db, `INSERT INTO projects(id,name) VALUES('other','Other');
 INSERT INTO admin_projects(admin_id,project_id) VALUES('operator','project');
 UPDATE admins SET global_projects=false,permissions='["statuspage.view"]' WHERE id='operator';
 INSERT INTO nodes(id,project_id,name,ip,country_code,status,management_mode) VALUES
 ('node','project','Entry','192.0.2.1','PL','active','axottle_managed'),
 ('node2','other','Secret','192.0.2.2','DE','active','axottle_managed')`)
	api := nativeengine.NewAPIPlane(db, nil)
	call := func(method, path, body string, want int) string {
		t.Helper()
		r := fixtureRequest(method, "statuspage/"+path, body)
		w := httptest.NewRecorder()
		if !api.Handle(w, r) || w.Code != want {
			t.Fatalf("%s %s: got %d want %d: %.200s", method, path, w.Code, want, w.Body.String())
		}
		return w.Body.String()
	}
	for _, key := range []string{"incident", "maintenance", "publish", "origin", "unpublish"} {
		call("POST", key, "{}", 403)
	}
	call("GET", "preview/other/api/status", "", 404)
	call("GET", "page?project_id=other", "", 403)
	call("PUT", "draft", "{}", 403)
	body := call("GET", "page", "", 200)
	if !strings.Contains(body, `"countries":["PL"]`) || strings.Contains(body, `"DE"`) {
		t.Fatal(body)
	}
	req := fixtureRequest("GET", "statuspage/page", "")
	req.Header.Set("X-Axottle-Project", "other")
	w := httptest.NewRecorder()
	if !api.Handle(w, req) || w.Code != 403 {
		t.Fatal(w.Code)
	}
	req = fixtureRequest("PUT", "statuspage/draft", "{}")
	req.Header.Del("Authorization")
	req.AddCookie(&http.Cookie{Name: "axo_session", Value: "fixture-session"})
	req.Header.Set("Origin", "https://elsewhere.test")
	w = httptest.NewRecorder()
	if !api.Handle(w, req) || w.Code != 403 {
		t.Fatal("cross-origin write accepted")
	}
	fixtureSQL(t, db, `UPDATE admins SET permissions='["statuspage.view","statuspage.edit"]'`)
	draft := `{"version":0,"draft":{"brand":"Local","countries":["PL"],"period":7,"alerts":true}}`
	call("PUT", "draft", strings.Replace(draft, "PL", "DE", 1), 400)
	call("PUT", "draft", strings.Replace(draft, `"alerts"`, `"incident":"forbidden","alerts"`, 1), 403)
	call("PUT", "draft", strings.Replace(draft, `"alerts"`, `"subscription_probe":"https://example.org","alerts"`, 1), 400)
	created := call("PUT", "draft", draft, 200)
	var v struct {
		Slug string `json:"slug"`
	}
	if err := json.Unmarshal([]byte(created), &v); err != nil || v.Slug == "" {
		t.Fatal(created)
	}
	call("PUT", "draft", draft, 409)
	call("POST", "publish", `{"version":1}`, 403)
	public := func(want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		api.StatusPages.Public(w, httptest.NewRequest("GET", "/status/"+v.Slug+"/api/status", nil))
		if w.Code != want {
			t.Fatalf("public: got %d want %d", w.Code, want)
		}
		return w.Body.String()
	}
	public(404)
	if !strings.Contains(call("GET", "preview/project/api/status", "", 200), "Local") {
		t.Fatal("preview not available")
	}
	fixtureSQL(t, db, `UPDATE admins SET permissions='["statuspage.view","statuspage.publish","statuspage.incidents"]'`)
	call("POST", "maintenance", `{"version":1,"text":"no"}`, 403)
	call("POST", "incident", `{"version":1,"text":"planned update"}`, 200)
	call("POST", "publish", `{"version":1}`, 409)
	call("POST", "publish", `{"version":2}`, 200)
	before := public(200)
	if !strings.Contains(before, "planned update") || strings.Contains(before, "project_id") || strings.Contains(before, "subscription_probe") {
		t.Fatal(before)
	}
	call("POST", "incident", `{"version":3,"text":"secret draft"}`, 200)
	if public(200) != before {
		t.Fatal("draft changed live data")
	}
	call("POST", "unpublish", `{"version":4}`, 200)
	public(404)
	fixtureSQL(t, db, `UPDATE admins SET permissions='[]'`)
	call("GET", "page", "", 403)
	call("GET", "preview/project/api/status", "", 403)
}

func TestStatusPageOnCommonSchema(t *testing.T) {
	db := engineFixture(t, "")
	api := nativeengine.NewAPIPlane(db, nil)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "page", ""},
		{"PUT", "draft", `{"version":0,"draft":{"brand":"Test","description":"Updates","period":30}}`},
		{"POST", "publish", `{"version":1}`},
	} {
		w := httptest.NewRecorder()
		if !api.Handle(w, fixtureRequest(tc.method, "statuspage/"+tc.path, tc.body)) || w.Code != 200 {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
	}
}
