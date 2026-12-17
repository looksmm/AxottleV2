package statuspage

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestRegionState(t *testing.T) {
	for _, tc := range []struct {
		nodes []status
		want  status
	}{
		{nil, unknown}, {[]status{up, up}, up}, {[]status{up, unknown}, unknown},
		{[]status{up, down}, partial}, {[]status{down, unknown}, partial},
		{[]status{down, down}, down}, {[]status{"invalid"}, unknown},
		{[]status{partial}, partial}, {[]status{partial, down}, partial},
		{[]status{up, partial}, partial},
	} {
		if got := aggregate(tc.nodes); got != tc.want {
			t.Errorf("%v: got %q want %q", tc.nodes, got, tc.want)
		}
	}
}

func TestMissingMinutes(t *testing.T) {
	var h history
	start := time.Date(2026, 12, 12, 20, 57, 0, 0, time.UTC)
	h.record(start, []string{"DE"}, sample{"DE": up})
	h.record(start.Add(24*time.Hour+6*time.Minute), []string{"DE", "PL"}, sample{"DE": up, "PL": up})
	want := []day{{Date: "2026-12-12", OK: 1, Missing: 2}, {Date: "2026-12-13", Missing: 1440}, {Date: "2026-12-14", OK: 1, Missing: 3}}
	if !reflect.DeepEqual(h.Items[0].Days, want) || len(h.Items[1].Days) != 1 || h.Items[1].Days[0].Missing != 0 || len(h.Events) != 0 {
		t.Fatal(h)
	}
}

func TestRegionHistory(t *testing.T) {
	h := history{}
	start := time.Date(2026, 12, 12, 20, 59, 25, 0, time.UTC)
	keys := []string{"PL"}
	h.record(start, keys, sample{"PL": up, "private": down})
	h.record(start.Add(time.Second), keys, sample{"PL": down})
	if len(h.Items) != 1 || h.Items[0].Days[0].OK != 1 || h.Events == nil || len(h.Events) != 0 {
		t.Fatal(h)
	}
	h.record(start.Add(time.Minute), keys, sample{"PL": partial})
	h.record(start.Add(2*time.Minute), keys, nil)
	if len(h.Events) != 1 || h.Events[0].Ended != nil || h.Items[0].State != unknown {
		t.Fatal(h)
	}
	h.record(start.Add(3*time.Minute), keys, sample{"PL": down})
	h.record(start.Add(4*time.Minute), keys, sample{"PL": up})
	want := []day{{Date: "2026-12-12", OK: 1}, {Date: "2026-12-13", OK: 1, Missing: 1, Failed: 2}}
	if !reflect.DeepEqual(h.Items[0].Days, want) || len(h.Events) != 1 || h.Events[0].Ended == nil {
		t.Fatal(h)
	}
	path := filepath.Join(t.TempDir(), "history.json")
	b, err := json.Marshal(h)
	if err != nil || bytes.Contains(b, []byte("private")) {
		t.Fatal(err)
	}
	if err = saveHistory(path, b); err != nil {
		t.Fatal(err)
	}
	restored, err := loadHistory(path)
	if err != nil || !reflect.DeepEqual(h, restored) {
		t.Fatal(err, restored)
	}
	restored.record(start.AddDate(0, 0, 95), keys, sample{"PL": up})
	if len(restored.Events) != 0 || len(restored.Items[0].Days) != historyDays ||
		restored.Items[0].Days[0].Missing != 1440 ||
		restored.Items[0].Days[historyDays-1] != (day{Date: "2027-03-17", OK: 1, Missing: 1439}) {
		t.Fatal(restored)
	}
	if err = os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = loadHistory(path); err == nil {
		t.Fatal("corrupt history accepted")
	}
}

func TestPublicSurface(t *testing.T) {
	a := new(api)
	get := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}
	if get("GET", "/api/status").Code != 503 {
		t.Fatal("initial response must be unavailable")
	}
	b := []byte(`{"updated":"2026-12-12T21:05:00Z"}`)
	a.latest.Store(&b)
	for _, p := range []string{"/", "/mark.svg", "/site.js", "/horizon.js", "/style.css", "/api/status"} {
		w := get("GET", p)
		if w.Code != 200 || w.Body.Len() == 0 || w.Header().Get("Content-Security-Policy") == "" {
			t.Error(p)
		}
		w = get("HEAD", p)
		if w.Code != 200 || w.Body.Len() != 0 {
			t.Error("HEAD", p)
		}
	}
	_, shared := HorizonArtwork()
	css := get("GET", "/style.css").Body.Bytes()
	if !bytes.HasPrefix(css, shared["horizon.css"]) || !bytes.Contains(css, []byte(".history-area")) {
		t.Fatal("missing shared Horizon or status styles")
	}
	if bytes.Contains(get("GET", "/").Body.Bytes(), []byte("horizon.css")) {
		t.Fatal("new asset route would require proxy changes")
	}
	w := get("GET", "/api/status")
	if w.Header().Get("Cache-Control") != "no-store" || !bytes.Equal(w.Body.Bytes(), b) {
		t.Fatal("invalid snapshot")
	}
	if get("POST", "/api/status").Code != 405 {
		t.Fatal("method")
	}
	for _, p := range []string{"/history.json", "/../history.json", "/api/users", "/metrics", "/.env", "/web/"} {
		if get("GET", p).Code != 404 {
			t.Error(p)
		}
	}
}

func TestSharedFlagsInPublicAndAdminScripts(t *testing.T) {
	for _, path := range []string{"/site.js", "/axottle-assets/statuspage.js", oldChunk, newChunk} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if path == "/site.js" {
			new(api).ServeHTTP(w, req)
		} else if !AdminAsset(w, req) {
			t.Fatalf("missing admin asset %s", path)
		}
		src := w.Body.Bytes()
		if w.Code != 200 || bytes.Count(src, []byte("const flagCatalog = ")) != 1 ||
			!bytes.Contains(src, []byte("function countryFlag(")) || !bytes.Contains(src, []byte("countryFlag(k)")) {
			t.Fatalf("country flags not wired into %s", path)
		}
		for _, k := range []string{"nl", "de", "pl", "ee", "fi", "tr", "us", "ru"} {
			if !bytes.Contains(src, []byte(`"`+k+`": "<svg `)) {
				t.Errorf("%s missing local artwork for %s", path, k)
			}
		}
	}
}

func TestDomainProbe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/204":
			w.WriteHeader(204)
		case "/redirect":
			http.Redirect(w, r, "/204", 302)
		case "/failure":
			w.WriteHeader(502)
		default:
			w.WriteHeader(200)
		}
	}))
	defer srv.Close()
	for path, want := range map[string]status{"/204": up, "/redirect": down, "/failure": down, "/": down} {
		if got := probe(context.Background(), srv.URL+path); got != want {
			t.Errorf("%s: got %v", path, got)
		}
	}
}
