package core

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProviderCatalogAndIcons(t *testing.T) {
	dir := t.TempDir()
	name := "/_next/static/chunks/renamed.js"
	full := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"\"", "'", `\x22`, `\u0022`, `\"`} {
		source := "[[" + q + "Aeza" + q + "," + q + "aeza.net" + q + "]] https://www.google.com/s2/favicons?domain="
		if err := os.WriteFile(full, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		newStaticUIHandler(dir).ServeHTTP(w, httptest.NewRequest("GET", name, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), q+"qwins.co"+q) || !strings.Contains(w.Body.String(), q+"dhost.su"+q) || strings.Contains(w.Body.String(), "google.com") || !bytes.Equal(providerCatalog(w.Body.Bytes()), w.Body.Bytes()) {
			t.Fatal(q, w.Code, w.Body)
		}
	}
	for _, domain := range []string{"dhost.su", "qwins.co"} {
		w := httptest.NewRecorder()
		serveProviderIcon(w, httptest.NewRequest("GET", "/axottle-assets/provider-icon?domain="+domain, nil))
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "image/") || w.Body.Len() < 100 {
			t.Fatal(domain, w.Code)
		}
	}
}

func TestNodeHostIconPaths(t *testing.T) {
	for name, icon := range map[string][]byte{"dhost-su": dhostIcon, "qwins-hoster": qwinsIcon} {
		w := httptest.NewRecorder()
		(&Server{}).ServeHTTP(w, httptest.NewRequest("GET", "/assets/providers/"+name+".png", nil))
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), icon) {
			t.Errorf("%s host label lost its local icon: %d", name, w.Code)
		}
	}
}

// Static chunks can be requested in ranges. JSON projections require a full body.
func TestEngineProxyRangeByRoute(t *testing.T) {
	socket := engineFixture(t, "v1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Errorf("unexpected validators or encoding on %s", r.URL.Path)
		}
		w.Header().Set("X-Received-Range", r.Header.Get("Range"))
		w.WriteHeader(http.StatusNoContent)
	}))
	s, err := New(Config{Version: "v1", EngineSocket: socket})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for path, want := range map[string]string{
		"/_next/static/chunks/vendor.js": "bytes=0-63",
		"/api/v1/nodes/test/agent/tasks": "",
		"/api/v1/nodes/test/network":     "",
	} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Range", "bytes=0-63")
		r.Header.Set("If-None-Match", `"v1"`)
		r.Header.Set("If-Modified-Since", "Thu, 01 Jan 1970 00:00:00 GMT")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if got := w.Header().Get("X-Received-Range"); w.Code != http.StatusNoContent || got != want {
			t.Errorf("%s: status=%d, upstream Range=%q, want %q", path, w.Code, got, want)
		}
	}
}
