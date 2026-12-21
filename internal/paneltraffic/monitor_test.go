package paneltraffic

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func fixedClock() (*Monitor, *time.Time) {
	m := New()
	now := time.Unix(1_800_000_000, 0)
	m.now = func() time.Time { return now }
	m.start = now
	return m, &now
}

func perform(m *Monitor, peer, path string, code int) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	r.RemoteAddr = peer
	w := httptest.NewRecorder()
	m.Serve(w, r, r.Clone(r.Context()), func(w http.ResponseWriter, r, proxy *http.Request) { w.WriteHeader(code) })
	return w
}

func TestIsolationAndRecovery(t *testing.T) {
	m, now := fixedClock()
	peer := "192.0.2.1:42"
	for range policies[login].burst {
		if w := perform(m, peer, "/api/v1/auth/login", 204); w.Code != 204 {
			t.Fatal(w.Code)
		}
	}
	w := perform(m, "192.0.2.1:99", "/api/v1/auth/login", 204)
	if w.Code != 429 || w.Header().Get("Retry-After") != "1" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w)
	}
	for _, p := range []string{"/api/v1/nodes", "/health", "/new/security", Path, "/agent/v1/tasks/poll"} {
		if w := perform(m, peer, p, 204); w.Code != 204 {
			t.Fatal(p, w.Code)
		}
	}
	if perform(m, "192.0.2.2:1", "/api/v1/auth/login", 204).Code != 204 {
		t.Fatal("unrelated address")
	}
	*now = now.Add(time.Second)
	if perform(m, peer, "/api/v1/auth/login", 204).Code != 204 {
		t.Fatal("automatic recovery")
	}
	report := m.Snapshot()
	if report.LastMinute.Limited != 1 || report.Active != 0 || report.Groups[login].Limited != 1 || report.Peak == 0 || !slices.Contains(report.Signals, "limited") {
		t.Fatal(report.LastMinute)
	}
	*now = now.Add(time.Minute)
	if v := m.Snapshot(); v.LastMinute.Requests != 0 || v.Groups[login].Requests == 0 || len(v.Signals) > 0 {
		t.Fatal("60-second window")
	}
	*now = now.Add(15 * time.Minute)
	if v := m.Snapshot(); len(v.Sources) != 0 || v.Groups[login].Requests != 0 {
		t.Fatal("15-minute window")
	}
}

func TestBytesPrivacyAndHTTP(t *testing.T) {
	m, _ := fixedClock()
	r := httptest.NewRequest("POST", "/api/v1/nodes?s=hidden", strings.NewReader("request-private"))
	r.RemoteAddr = "[2001:db8:1::1]:120"
	r.Header.Set("Authorization", "Bearer private-key")
	r.Header.Set("Cookie", "secret-cookie")
	expected := requestSize(r) + int64(len("request-private"))
	r.ContentLength = 12345678
	w := httptest.NewRecorder()
	m.Serve(w, r, r.Clone(r.Context()), func(w http.ResponseWriter, r, p *http.Request) {
		raw, e := io.ReadAll(p.Body)
		if e != nil || string(raw) != "request-private" || p.Body != r.Body {
			t.Fatal("body changed")
		}
		w.WriteHeader(403)
		io.WriteString(w, "response")
		if e := http.NewResponseController(w).Flush(); e != nil {
			t.Fatal(e)
		}
	})
	v := m.Snapshot()
	if !w.Flushed || v.LastMinute.Denied != 1 || v.LastMinute.Received != expected || v.LastMinute.Sent != 8 || len(v.Sources) != 1 {
		t.Fatal(v.LastMinute)
	}
	raw, _ := json.Marshal(v)
	for _, x := range []string{"private", "hidden", "secret-cookie", "2001:db8", "/api/v1/nodes"} {
		if strings.Contains(string(raw), x) {
			t.Fatal("report retained request data")
		}
	}
	if m.sourceKey("[2001:db8:1::1]:1") != m.sourceKey("[2001:db8:1::2]:2") || m.sourceKey("192.0.2.1:1") == New().sourceKey("192.0.2.1:1") {
		t.Fatal("pseudonym scope")
	}
	r = httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(strings.Repeat("x", 16385)))
	w = httptest.NewRecorder()
	m.Serve(w, r, r.Clone(r.Context()), func(http.ResponseWriter, *http.Request, *http.Request) { t.Fatal("oversized login forwarded") })
	if w.Code != 413 || m.Snapshot().LastMinute.TooLarge != 1 {
		t.Fatal(w.Code)
	}
}

func TestBoundedSourcesAndSignals(t *testing.T) {
	m, now := fixedClock()
	for i := range maxSources + 100 {
		var id sourceID
		id[0], id[1] = byte(i), byte(i>>8)
		s, decision := m.begin(id, service)
		m.finish(s, service, decision, 404, 17, 26)
	}
	v := m.Snapshot()
	if !v.Partial || len(m.sources) != maxSources || len(v.Sources) != 5 || v.LastMinute.Requests != maxSources+100 || !slices.Contains(v.Signals, "not_found") {
		t.Fatal(v.LastMinute)
	}
	*now = now.Add(16 * time.Minute)
	for range 24 {
		perform(m, "192.0.2.4:20", "/api/v1/projects", 403)
	}
	for range 8 {
		perform(m, "192.0.2.4:20", "/api/v1/projects", 503)
	}
	v = m.Snapshot()
	if len(m.sources) != 1 || v.Partial || !slices.Contains(v.Signals, "denied") || !slices.Contains(v.Signals, "errors") {
		t.Fatal(v.Signals)
	}
}

func TestConcurrencyAndGlobalBudget(t *testing.T) {
	m, now := fixedClock()
	var wg sync.WaitGroup
	release := make(chan struct{})
	ready := make(chan struct{}, policies[login].concurrent)
	for i := range policies[login].concurrent {
		wg.Go(func() {
			s, decision := m.begin(m.sourceKey(fmt.Sprintf("192.0.2.%d:1", i)), login)
			if decision != admitted {
				t.Error("early refusal")
			}
			ready <- struct{}{}
			<-release
			m.finish(s, login, decision, 200, 0, 0)
		})
	}
	for range policies[login].concurrent {
		<-ready
	}
	w := perform(m, "192.0.2.201:1", "/api/v1/auth/login", 204)
	close(release)
	wg.Wait()
	if v := m.Snapshot(); w.Code != 429 || v.Active != 0 || v.Groups[login].LastMinute.ByConcurrency != 1 {
		t.Fatal("concurrency guard")
	}
	*now = now.Add(time.Minute)
	for i := range policies[login].totalBurst + 1 {
		w = perform(m, fmt.Sprintf("198.51.100.%d:1", i), "/api/v1/auth/login", 204)
		if (i == policies[login].totalBurst) != (w.Code == 429) {
			t.Fatal("shared budget", i, w.Code)
		}
	}
	if v := m.Snapshot().Groups[login].LastMinute; v.ByRate != 1 || v.Limited != 1 || v.ByConcurrency != 0 {
		t.Fatal(v)
	}
}

func TestEarlyExitReleasesCapacity(t *testing.T) {
	m, _ := fixedClock()
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("lost handler panic")
			}
		}()
		r := httptest.NewRequest("GET", "/new/security", nil)
		m.Serve(httptest.NewRecorder(), r, r.Clone(r.Context()), func(http.ResponseWriter, *http.Request, *http.Request) { panic("test") })
	}()
	if r := m.Snapshot(); r.Active != 0 || r.LastMinute.Errors != 1 {
		t.Fatal(r.Active, r.LastMinute)
	}
}

func TestWarningsAreCoalescedPerGroup(t *testing.T) {
	m, now := fixedClock()
	s, decision := m.begin(sourceID{}, login)
	if m.finish(s, login, decision, 429, 0, 0) {
		t.Fatal("downstream limit recorded as a Core rejection")
	}
	reject := func(g group) bool {
		m.active[g] = policies[g].concurrent
		src, why := m.begin(sourceID{}, g)
		m.active[g] = 0
		if why != concurrentLimit {
			t.Fatal("expected a local rejection")
		}
		return m.finish(src, g, why, 429, 0, 0)
	}
	if !reject(login) || reject(login) || !reject(api) {
		t.Fatal("one warning per group")
	}
	*now = now.Add(59 * time.Second)
	if reject(login) {
		t.Fatal("warning repeated too early")
	}
	*now = now.Add(time.Second)
	if !reject(login) || m.Snapshot().Groups[login].Limited != 5 {
		t.Fatal("suppression must expire and preserve counters")
	}
}
