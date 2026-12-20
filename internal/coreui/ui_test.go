package coreui

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func checkImageAlias(t *testing.T, h http.Handler, original, target string) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, original, nil))
	if w.Code != http.StatusTemporaryRedirect || w.Header().Get("Location") != target || w.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("%s: expected temporary redirect to %s, got %d %v", original, target, w.Code, w.Header())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
	if w.Code != http.StatusOK || w.Body.Len() == 0 || !strings.HasPrefix(w.Header().Get("Content-Type"), "image/") || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("%s: expected immutable image, got %d %v", target, w.Code, w.Header())
	}
}

func TestImageAliases(t *testing.T) {
	const target = "/_assets/logo.0123456789abcdef.png"
	static := fstest.MapFS{
		"image-aliases.json": {Data: []byte(`{"/logo.png":"/_assets/logo.0123456789abcdef.png"}`)},
		target[1:]:           {Data: []byte("image")},
	}
	h := serveUI(static)
	checkImageAlias(t, h, "/logo.png?v=old", target)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/missing.png", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown image: %d", w.Code)
	}
}

func TestEmbeddedImageAliases(t *testing.T) {
	if _, err := fs.Stat(files, "static/index.html"); err != nil {
		t.Skip("build the embedded UI to check the exported images")
	}
	raw, err := files.ReadFile("static/image-aliases.json")
	if err != nil {
		t.Fatal(err)
	}
	var aliases map[string]string
	if err := json.Unmarshal(raw, &aliases); err != nil {
		t.Fatal(err)
	}
	h := Handler()
	for source, target := range aliases {
		if _, err := fs.Stat(files, "static"+source); err == nil {
			t.Errorf("%s is still embedded twice", source)
		}
		checkImageAlias(t, h, source, target)
	}
}
