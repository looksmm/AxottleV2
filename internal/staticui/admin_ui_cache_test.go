package staticui

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
)

func TestAdminAssetCaching(t *testing.T) {
	files := fstest.MapFS{
		"index.html":                           {Data: []byte("page")},
		"logo.png":                             {Data: []byte("original")},
		"_assets/mascot.0123456789abcdef.webp": {Data: []byte("optimized")},
		"_next/static/chunks/app-012345.js":    {Data: []byte("javascript")},
	}
	for _, name := range []string{"/", "/logo.png", "/_assets/mascot.0123456789abcdef.webp", "/_next/static/chunks/app-012345.js"} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest("GET", name, nil)
			w := httptest.NewRecorder()
			Serve(w, r, files)
			want := "no-cache"
			if strings.HasPrefix(name, "/_") {
				want = "public, max-age=31536000, immutable"
			}
			if w.Code != 200 || w.Header().Get("Cache-Control") != want || w.Header().Get("ETag") == "" {
				t.Fatalf("initial response: %d %v", w.Code, w.Header())
			}
			for _, etag := range []string{w.Header().Get("ETag"), "W/" + w.Header().Get("ETag")} {
				r.Header.Set("If-None-Match", etag)
				cached := httptest.NewRecorder()
				Serve(cached, r, files)
				if cached.Code != http.StatusNotModified || cached.Body.Len() != 0 {
					t.Fatalf("conditional request: %d %s", cached.Code, cached.Body.String())
				}
			}
			head := httptest.NewRecorder()
			Serve(head, httptest.NewRequest("HEAD", name, nil), files)
			if head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
				t.Fatalf("HEAD: %d %v", head.Code, head.Header())
			}
		})
	}
	// An unversioned file must invalidate after an update under the same URL.
	first := httptest.NewRecorder()
	Serve(first, httptest.NewRequest("GET", "/logo.png", nil), files)
	files["logo.png"].Data = []byte("updated")
	req := httptest.NewRequest("GET", "/logo.png", nil)
	req.Header.Set("If-None-Match", first.Header().Get("ETag"))
	updated := httptest.NewRecorder()
	Serve(updated, req, files)
	if updated.Code != 200 || updated.Body.String() != "updated" {
		t.Fatal("updated asset was stale")
	}
}

func TestAdminMissingAssetsNeverReturnHTML(t *testing.T) {
	for _, url := range []string{"/logo-missing.png", "/_assets/missing.webp", "/_next/static/missing.js", "/assets/missing", "/mascots/missing.png"} {
		w := httptest.NewRecorder()
		Serve(w, httptest.NewRequest("GET", url, nil), fakeFS())
		if w.Code != 404 || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "ROOT-REDIRECT") {
			t.Fatalf("%s: %d %s", url, w.Code, w.Body.String())
		}
	}
}

func TestImmutableHandlerCachesAndCompressesAssetsAndFlight(t *testing.T) {
	bigJS := strings.Repeat("console.log('axottle-panel');\n", 100)
	bigFlight := strings.Repeat("0:[\"$\",\"div\",null,{\"children\":\"tab\"}]\n", 60)
	files := fstest.MapFS{
		"_next/static/chunks/app.js": {Data: []byte(bigJS)},
		"new/nodes.txt":              {Data: []byte(bigFlight)},
	}
	h := NewHandler(files)

	req := httptest.NewRequest("GET", "/_next/static/chunks/app.js", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || w.Header().Get("Content-Encoding") != "gzip" || w.Body.Len() >= len(bigJS) {
		t.Fatalf("asset gzip failed: code=%d enc=%q len=%d", w.Code, w.Header().Get("Content-Encoding"), w.Body.Len())
	}
	gz, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(gz)
	_ = gz.Close()
	if err != nil || string(decoded) != bigJS {
		t.Fatal("decoded JS mismatch", err)
	}
	req.Header.Set("If-None-Match", w.Header().Get("ETag"))
	cached := httptest.NewRecorder()
	h.ServeHTTP(cached, req)
	if cached.Code != http.StatusNotModified || cached.Body.Len() != 0 {
		t.Fatalf("expected 304 on cached gzip asset, got %d", cached.Code)
	}

	flightReq := httptest.NewRequest("GET", "/new/nodes.txt?_rsc=abc", nil)
	flightReq.Header.Set("RSC", "1")
	flightReq.Header.Set("Accept-Encoding", "gzip")
	fw := httptest.NewRecorder()
	h.ServeHTTP(fw, flightReq)
	if fw.Code != 200 || fw.Header().Get("Content-Encoding") != "gzip" || fw.Header().Get("ETag") == "" {
		t.Fatalf("flight gzip/etag failed: code=%d headers=%v", fw.Code, fw.Header())
	}
	flightReq.Header.Set("If-None-Match", fw.Header().Get("ETag"))
	fwCached := httptest.NewRecorder()
	h.ServeHTTP(fwCached, flightReq)
	if fwCached.Code != http.StatusNotModified || fwCached.Body.Len() != 0 {
		t.Fatalf("expected 304 on cached flight payload, got %d", fwCached.Code)
	}
}

func TestFlightTemplateNeverCachesResourceIDs(t *testing.T) {
	files := fstest.MapFS{
		"new/nodes/placeholder.txt": {Data: []byte(`{"id":"placeholder"}`)},
	}
	var cache sync.Map
	for _, id := range []string{"first", "second", "first"} {
		r := httptest.NewRequest(http.MethodGet, "/new/nodes/"+id+".txt", nil)
		r.Header.Set("RSC", "1")
		w := httptest.NewRecorder()
		serveFlight(w, r, files, &cache)
		if got := w.Body.String(); got != `{"id":"`+id+`"}` {
			t.Fatalf("unexpected resource: %s", got)
		}
	}
	count := 0
	cache.Range(func(k, v any) bool {
		count++
		if k != "flight:new/nodes/placeholder.txt" || string(v.(*cachedAsset).body) != `{"id":"placeholder"}` {
			t.Errorf("unexpected cache entry %v", k)
		}
		return true
	})
	if count != 1 {
		t.Fatalf("cached %d entries, want one shared template", count)
	}
}

func TestAssetGzipIsLazyAndConcurrent(t *testing.T) {
	body := strings.Repeat("const enabled=true;\n", 1024)
	asset := buildCachedAsset("app.js", []byte(body))
	w := httptest.NewRecorder()
	writeAsset(w, httptest.NewRequest("GET", "/app.js", nil), "app.js", asset)
	if asset.gzipBody != nil || w.Header().Get("Vary") != "Accept-Encoding" || w.Body.String() != body {
		t.Fatal("identity request must not compute gzip")
	}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			req := httptest.NewRequest("GET", "/app.js", nil)
			if i%2 == 0 {
				req.Header.Set("Accept-Encoding", "gzip")
			}
			rec := httptest.NewRecorder()
			writeAsset(rec, req, "app.js", asset)
			if i%2 == 0 {
				if rec.Header().Get("Content-Encoding") != "gzip" || rec.Header().Get("ETag") == asset.etag {
					t.Error("missing distinct gzip representation")
				}
			} else if rec.Body.String() != body || rec.Header().Get("ETag") != asset.etag {
				t.Error("identity response changed under concurrent compression")
			}
		})
	}
	wg.Wait()
}
