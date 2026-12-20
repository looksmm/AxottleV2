package core

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/paneltraffic"
)

func TestPanelTrafficOwnerScope(t *testing.T) {
	socket := engineFixture(t, "v1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/auth/me" || r.Method != "GET" {
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		switch r.Header.Get("Cookie") {
		case "session=test-owner":
			fmt.Fprint(w, `{"is_bootstrap_superuser":true}`)
		case "session=test-project":
			fmt.Fprint(w, `{"permissions":["security.manage","global.admin"],"is_bootstrap_superuser":false}`)
		default:
			w.WriteHeader(401)
		}
	}))
	for _, source := range []bool{false, true} {
		srv, err := New(Config{Version: "v1", SourceEngine: source, EngineSocket: socket, SourceUI: http.NotFoundHandler(), SecurityDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()
		for _, tc := range []struct {
			method, cookie string
			code           int
		}{
			{"GET", "", 403}, {"GET", "session=test-project", 403}, {"POST", "session=test-owner", 405}, {"GET", "session=test-owner", 200},
		} {
			r := httptest.NewRequest(tc.method, paneltraffic.Path+"?scope=example-private", nil)
			r.Header.Set("Cookie", tc.cookie)
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, r)
			if w.Code != tc.code || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
				t.Fatal(w.Code, w.Header())
			}
			if tc.code != 200 {
				if w.Body.Len() > 0 {
					t.Fatal("traffic data in denied response")
				}
				continue
			}
			var report paneltraffic.Report
			if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil || report.LastMinute.Denied != 2 || report.LastMinute.Requests != 3 {
				t.Fatal(err, report.LastMinute)
			}
			if strings.Contains(w.Body.String(), "example-private") || strings.Contains(w.Body.String(), "test-owner") {
				t.Fatal("private fields in response")
			}
		}
		settings := paneltraffic.Defaults()
		settings.Login = 3
		body, _ := json.Marshal(settings)
		for _, tc := range []struct {
			method, cookie, origin string
			code                   int
		}{
			{"GET", "", "", 403},
			{"GET", "session=test-project", "", 403},
			{"PUT", "session=test-project", "https://panel.example", 403},
			{"PUT", "session=test-owner", "https://other.example", 403},
			{"PUT", "session=test-owner", "https://panel.example", 200},
			{"GET", "session=test-owner", "", 200},
		} {
			r := httptest.NewRequest(tc.method, "https://panel.example"+paneltraffic.SecurityPath, strings.NewReader(string(body)))
			// Give the policy checks a fresh monitoring budget, independent
			// of the previous traffic API checks.
			r.RemoteAddr = "192.0.2.41:1234"
			r.Header.Set("Cookie", tc.cookie)
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, r)
			if w.Code != tc.code || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
				t.Fatal(tc.method, tc.code, w.Code)
			}
			if tc.code != 200 && w.Body.Len() != 0 {
				t.Fatal("data in denied response")
			}
			if tc.code == 200 {
				var v paneltraffic.Overview
				if json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Settings.Revision != 2 || v.Settings.Login != 3 {
					t.Fatal("saved settings unavailable")
				}
			}
		}
		for _, tc := range []struct {
			cookie string
			code   int
		}{{"", 403}, {"session=test-project", 403}, {"session=test-owner", 200}} {
			r := httptest.NewRequest(http.MethodPatch, "https://panel.example"+paneltraffic.SecurityPath, strings.NewReader(`{"revision":2,"enabled":false}`))
			r.RemoteAddr = "192.0.2.42:1234"
			r.Header.Set("Cookie", tc.cookie)
			r.Header.Set("Origin", "https://panel.example")
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, r)
			if w.Code != tc.code || srv.traffic.Snapshot().Paused != (tc.code == 200) {
				t.Fatal("owner-only switch", tc.code, w.Code)
			}
		}
	}
}

func TestPanelTrafficTrustedPeerAndForwarding(t *testing.T) {
	count := 0
	srv, e := New(Config{Version: "test", TrustedProxies: []string{"127.0.0.1"}, Application: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { count++; w.WriteHeader(http.StatusNoContent) })})
	if e != nil {
		t.Fatal(e)
	}
	defer srv.Close()
	call := func(peer, source string) int {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
		r.RemoteAddr = peer
		r.Header.Set("X-Forwarded-For", source)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Header().Get("X-Frame-Options") != "DENY" {
			t.Fatal("missing response policy")
		}
		return w.Code
	}
	for i := range 10 {
		if code := call("192.0.2.1:8080", fmt.Sprintf("198.51.100.%d", i)); code != 204 {
			t.Fatal(code)
		}
	}
	if code := call("127.0.0.1:80", "192.0.2.1"); code != 429 || count != 10 {
		t.Fatal(code, count)
	}
	if code := call("127.0.0.1:80", "192.0.2.2"); code != 204 || count != 11 {
		t.Fatal(code, count)
	}
}
