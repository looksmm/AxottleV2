package subpage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestSettings(t *testing.T) {
	for _, bad := range []string{"javascript:alert(1)", "https://u:pw@example.org", "//example.org", "https://", "http://example.org", "https://example.org\\@test", "https://example.org/ bad"} {
		s := Settings{Brand: "Demo", RenewURL: bad}
		if s.valid() {
			t.Errorf("accepted %q", bad)
		}
	}
	s := Settings{Brand: "  Demo  ", Preferred: "INCY", HelpURL: "https://example.org/?test=1&x=3"}
	if !s.valid() || s.Brand != "Demo" {
		t.Fatal(s)
	}
	s.Preferred = "invalid"
	if s.valid() {
		t.Fatal("unknown preferred app")
	}
}

func TestAccessBeforeDatabase(t *testing.T) {
	for _, tc := range []struct {
		method, path, body string
		view, deploy       bool
		code               int
	}{
		{"GET", "page", "", false, true, 403},
		{"POST", "publish", "{}", true, false, 403},
		{"PUT", "draft", "{}", true, false, 403},
		{"POST", "unpublish", "{}", false, true, 403},
		{"GET", "publish", "", true, true, 405},
		{"POST", "publish", `{"version":1,"draft":{}}`, true, true, 400},
		{"PUT", "draft", `{"version":0,"draft":{"brand":"OK","script":"x"}}`, true, true, 400},
		{"PUT", "draft", `{"version":0,"draft":{"brand":"OK","help_url":"javascript:alert()"}}`, true, true, 400},
	} {
		w := httptest.NewRecorder()
		New(nil).Manage(w, httptest.NewRequest(tc.method, "/", strings.NewReader(tc.body)), "p", "a", tc.path, func(perm string) bool {
			return perm == "subscription_page.view" && tc.view || perm == "subscription_page.deploy" && tc.deploy
		})
		if w.Code != tc.code {
			t.Fatal(tc, w.Code)
		}
	}
}

func TestNoPreviewOrEditorInPublicScript(t *testing.T) {
	if !bytes.Contains(client, []byte("sbpg")) || !bytes.Contains(client, []byte("mountain(canvas)")) || bytes.Contains(client, []byte("demo.invalid")) || bytes.Contains(client, []byte("/api/v1/")) || bytes.Contains(client, []byte("mountain();")) {
		t.Fatal("bad bundle boundary")
	}
	for _, p := range []string{oldChunk, newChunk, "/axottle-assets/subscription-page.js", "/axottle-assets/subscription-horizon.js"} {
		w := httptest.NewRecorder()
		if !Asset(w, httptest.NewRequest("GET", p, nil)) || w.Code != 200 || w.Body.Len() < 1000 {
			t.Fatal(p)
		}
	}
	if !bytes.Equal(AdjustLegacy([]byte(oldChunk)), []byte(newChunk)) {
		t.Fatal("route chunk not replaced")
	}
}

func TestPublication(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin := stdlib.OpenDB(*cfg)
	defer admin.Close()
	ns := fmt.Sprintf("subpage_test_%d", time.Now().UnixNano())
	if _, err = admin.Exec("CREATE SCHEMA " + ns); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec("DROP SCHEMA " + ns + " CASCADE")
	cfg.RuntimeParams["search_path"] = ns
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE projects(id text PRIMARY KEY,name text);INSERT INTO projects VALUES('one','First'),('two','Other')`); err != nil {
		t.Fatal(err)
	}
	s := New(db)
	call := func(id, method, path, body string, want int) record {
		t.Helper()
		w := httptest.NewRecorder()
		s.Manage(w, httptest.NewRequest(method, "/", strings.NewReader(body)), id, "test", path, func(string) bool { return true })
		if w.Code != want {
			t.Fatal(path, w.Code, w.Body.String())
		}
		var p record
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || p.Project != id {
				t.Fatal(err, p)
			}
		}
		return p
	}
	p := call("one", "PUT", "draft", `{"version":0,"draft":{"brand":"Visible","traffic":true}}`, 200)
	if p.Slug == "" || p.Published != nil {
		t.Fatal(p)
	}
	public := func(code int) {
		t.Helper()
		w := httptest.NewRecorder()
		s.Public(w, httptest.NewRequest("GET", "/", nil), p.Slug)
		if w.Code != code || w.Header().Get("Access-Control-Allow-Origin") != "*" {
			t.Fatal(w.Code)
		}
		if code == 200 {
			if strings.Contains(w.Body.String(), "draft") || strings.Contains(w.Body.String(), "project") || !strings.Contains(w.Body.String(), "Visible") {
				t.Fatal(w.Body.String())
			}
		}
	}
	public(404)
	call("one", "POST", "publish", `{"version":1}`, 200)
	call("one", "PUT", "draft", `{"version":2,"draft":{"brand":"Private draft"}}`, 200)
	call("one", "POST", "publish", `{"version":2}`, 409)
	call("two", "POST", "publish", `{"version":3}`, 409)
	public(200)
	call("one", "POST", "unpublish", `{"version":3}`, 200)
	public(404)
	if got := call("one", "GET", "page", "", 200); got.Draft.Brand != "Private draft" || got.Published != nil {
		t.Fatal(got)
	}
}
