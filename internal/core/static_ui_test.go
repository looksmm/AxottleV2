package core

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStaticUIHandlerRoutesAndFlowToolsInjection(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel, content string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("index.html", "<html><head><title>Home</title></head><body>root</body></html>")
	mustWrite("new/connection-units.html", `<html><head></head><body>cu<script>self.__next_f.push([1,"1:\"$Sreact.fragment\"\n0:{\"P\":null,\"c\":[\"\",\"new\",\"connection-units\"]}\n"])</script></body></html>`)
	mustWrite("new/connection-units/_.html", `<html><head></head><body>flow-editor<script>self.__next_f.push([1,"2:T4,test0:{\"P\":null,\"c\":[\"\",\"new\",\"connection-units\",\"placeholder\"],\"f\":[[[\"id\",\"placeholder\",\"d\"]]]}\n"])</script></body></html>`)
	mustWrite("new/nodes/_.html", `<html><head></head><body>node-view<script>self.__next_f.push([1,"0:{\"P\":null,\"c\":[\"\",\"new\",\"nodes\",\"placeholder\"]}\n"])</script></body></html>`)
	mustWrite("_next/static/chunks/app.js", "console.log('ok');")
	mustWrite("_next/static/chunks/app/new/connection-units/%5Bid%5D/page-test.js", "console.log('flow-id-chunk');")
	mustWrite("_next/static/chunks/app/new/nodes/%5Bid%5D/page-node.js", "console.log('node-id-chunk');")
	mustWrite("install/axottle-agent.sh", "#!/usr/bin/env bash\necho ok\n")

	h := newStaticUIHandler(dir)
	if h == nil {
		t.Fatal("expected non-nil staticUIHandler")
	}

	// Dynamic flow route resolves to _.html and injects flow-tools.js
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/new/connection-units/6eec5da2535abf6bd5ed329bd5c6dd24", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "flow-editor") || !strings.Contains(rec.Body.String(), "/axottle-assets/flow-tools.js") {
		t.Fatalf("unexpected dynamic flow response: code=%d body=%q", rec.Code, rec.Body.String())
	}

	// Static chunk gets immutable cache control and is NOT wrapped with HTML
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_next/static/chunks/app.js", nil))
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") || strings.Contains(rec.Body.String(), "flow-tools.js") {
		t.Fatalf("unexpected chunk response: code=%d cc=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}

	// Missing static chunk returns 404 (not index.html)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_next/static/chunks/missing.js", nil))
	if rec.Code != 404 {
		t.Fatalf("expected 404 for missing chunk, got %d", rec.Code)
	}

	// Percent-encoded dynamic Next.js chunks (%5Bid%5D) resolve both via encoded and decoded URLs
	for _, u := range []string{
		"/_next/static/chunks/app/new/connection-units/%5Bid%5D/page-test.js",
		"/_next/static/chunks/app/new/connection-units/[id]/page-test.js",
		"/_next/static/chunks/app/new/nodes/%5Bid%5D/page-node.js",
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, u, nil))
		if rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
			t.Fatalf("expected 200 immutable for dynamic chunk %s, got code=%d body=%q", u, rec.Code, rec.Body.String())
		}
	}

	// Synthesized Next.js RSC .txt payloads (both static pages and dynamic [id] routes)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/new/connection-units.txt?_rsc=abc123", nil))
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), "text/x-component") || !strings.Contains(rec.Body.String(), `"connection-units"`) {
		t.Fatalf("unexpected static RSC .txt response: code=%d ct=%q body=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/new/connection-units/flow-42.txt?_rsc=xyz", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"flow-42"`) || strings.Contains(rec.Body.String(), `"placeholder"`) || !strings.HasPrefix(rec.Body.String(), "2:T4,test0:") {
		t.Fatalf("unexpected dynamic RSC .txt response: code=%d body=%q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/new/nodes/node-99.txt?_rsc=xyz", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"node-99"`) {
		t.Fatalf("unexpected dynamic node RSC .txt response: code=%d body=%q", rec.Code, rec.Body.String())
	}

	// Installer script served with shell content-type
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/install/axottle-agent.sh", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "#!/usr/bin/env bash") {
		t.Fatalf("unexpected installer response: code=%d", rec.Code)
	}
}

func TestRetiredModulesDoesNotFallBackToUIOrEngine(t *testing.T) {
	dir := t.TempDir()
	for _, file := range []string{"index.html", "new/providers.html", "new/providers/orders.html", "new/cdn.html", "new/support.html", "new/support/tickets.html", "_next/static/chunks/app/new/support/page-test.js"} {
		name := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("stale export"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	h := newStaticUIHandler(dir)
	gateway := &Server{config: Config{SourceEngine: true}, proxy: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { t.Errorf("proxied %s %s", r.Method, r.URL.Path) })}
	for _, p := range []string{
		"/new/support", "/new/support/", "/new/support.html", "/new/support.txt",
		"/new/support/tickets", "/new/support/tickets.txt", "/new/support/ai/", "/support-panel",
		"/support/analytics/complaints/flows/example", "/_next/static/chunks/app/new/support/page-test.js",
		"/api/v1/support", "/api/v1/support/settings", "/api/v1/support/proxies/1",
		"/api/v1/support/tickets", "/new/%73upport/incidents",
		"/new/cdn", "/new/cdn.html", "/new/cdn.txt", "/new/%63dn", "/_next/static/chunks/app/new/cdn/page-test.js",
		"/api/v1/cdn/operations/id", "/api/v1/cdn-providers", "/api/v1/cdn-provider", "/api/v1/cdn-provider-accounts?include_archived=1",
		"/api/v1/cdn-provider-accounts/x/check", "/api/v1/telegram-proxies", "/api/v1/telegram-proxies/1/deploy",
		"/new/providers", "/new/providers.html", "/new/providers/orders", "/new/providers/orders.html", "/new/providers/orders.txt",
		"/new/%70roviders", "/new/providers.segments/tree.rsc", "/_next/static/chunks/app/new/providers/orders/page.js",
		"/api/v1/providers", "/api/v1/providers/accounts", "/api/v1/%70roviders/accounts/id/check", "/api/v1/providers/bundles",
		"/api/v1/providers/events", "/api/v1/providers/provisions/id", "/api/v1/providers/provisions",
		"/new/telepurte", "/new/telepurte/", "/new/telepurte.html", "/new/telepurte.txt", "/new/telepurte.segments/_tree.segment.rsc",
		"/new/%74elepurte", "/telepurte/sso", "/_next/static/chunks/app/new/telepurte/page-old.js",
		"/api/v1/telepurte", "/api/v1/telepurte/setup", "/api/v1/telepurte/installation", "/api/v1/telepurte/inventory/status", "/api/v1/telepurte/users/status",
	} {
		r := httptest.NewRequest("GET", p, nil)
		for _, method := range []string{"GET", "HEAD", "PATCH", "PUT", "POST", "DELETE"} {
			rec := httptest.NewRecorder()
			gateway.ServeHTTP(rec, httptest.NewRequest(method, p, nil))
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s %s returned %d", method, p, rec.Code)
			}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 404 {
			t.Errorf("%s returned %d", p, w.Code)
		}
	}
	for _, p := range []string{"/new/nodes/support", "/new/supporting", "/api/v1/supporting", "/api/v1/projects/support", "/new/connection-units/test",
		"/new/nodes/telepurte", "/api/v1/projects/telepurte", "/new/telepurte-project", "/statuspage/sso", "/new/connection-units/cdn", "/api/v1/auth/providers", "/api/v1/health/external-providers", "/axottle-assets/provider-icon?domain=dhost.su", "/new/nodes/providers", "/api/v1/projects/providers", "/new/providers-extra", "/api/v1/notifications/telegram", "/api/v1/auth/telegram", "/api/v1/integrations/cloudflare", "/api/v1/geo-assets/profiles", "/api/v1/statuspage/instances",
	} {
		if !publicPathAllowed(httptest.NewRequest("GET", p, nil).URL) {
			t.Errorf("unrelated page blocked: %s", p)
		}
	}
}

func TestGeoDirectLegacyRoute(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "new"), 0755); err != nil {
		t.Fatal(err)
	}
	const chunk = "static/chunks/app/new/geo-assets/page-0eb74e285370a57a.js"
	data := "<html><head></head><body><script>self.__next_f.push([1,\"1:" + chunk + "\\n\"])</script></body></html>"
	if err := os.WriteFile(filepath.Join(dir, "new", "geo-assets.html"), []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
	for _, native := range []bool{false, true} {
		h := newStaticUIHandler(dir)
		h.geoDirect = native
		for _, path := range []string{"/new/geo-assets", "/new/geo-assets?view=profiles", "/new/geo-assets.txt"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			want := native
			if w.Code != 200 || strings.Contains(w.Body.String(), "page-axottle-direct.js") != want || strings.Contains(w.Body.String(), chunk) == want {
				t.Fatalf("native=%v path=%s code=%v body=%s", native, path, w.Code, w.Body.String())
			}
		}
	}
}

func TestRetiredVPSDeleteOption(t *testing.T) {
	gateway := &Server{config: Config{SourceEngine: true}, proxy: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })}
	for path, want := range map[string]int{
		"/api/v1/nodes/a?provider=1":                     404,
		"/api/v1/nodes/a?remnawave=true&%70rovider=true": 404,
		"/api/v1/nodes/a?remnawave=true":                 204,
		"/api/v1/nodes/a":                                204,
	} {
		w := httptest.NewRecorder()
		gateway.ServeHTTP(w, httptest.NewRequest("DELETE", path, nil))
		if w.Code != want {
			t.Errorf("DELETE %s returned %d, want %d", path, w.Code, want)
		}
	}
}

func TestOnlyIndexCopiesRedirectToCurrentTabs(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "new"), 0700); err != nil {
		t.Fatal(err)
	}
	for f, s := range map[string]string{"index.html": "unused", "new/security.html": "unused", "new/agent-updates.html": "unused", "new/profile.html": "real"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h := newStaticUIHandler(dir)
	for path, want := range map[string]string{"/new/security/": "/new/abuse", "/new/agent-updates.html": "/new/settings?tab=updates", "/new/profile": ""} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path+"?next=ignored", nil))
		if w.Header().Get("Location") != want || (want == "" && w.Code != 200) {
			t.Fatal(path, w.Code, w.Header())
		}
	}
}
