package paneltraffic

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTrafficGroupWindow(t *testing.T) {
	m, now := fixedClock()
	*now = now.Add(55 * time.Second)
	const peer = "192.0.2.1:42"
	for range policies[login].burst {
		perform(m, peer, "/api/v1/auth/login", 401)
	}
	perform(m, peer, "/api/v1/auth/login", 204)
	perform(m, peer, "/api/v1/users", 429)
	perform(m, peer, "/new", 404)
	perform(m, peer, "/health", 503)
	perform(m, peer, Path, 403)
	perform(m, peer, "/agent/v1/tasks", 413)
	*now = now.Add(59 * time.Second)
	perform(m, peer, "/api/v1/users", 200)
	r := m.Snapshot()
	var all Counters
	for _, g := range r.Groups {
		c := g.LastMinute
		if c.Requests == 0 || c.Received == 0 || c.Limited != c.BySource+c.ByRate+c.ByConcurrency+c.ByHandler {
			t.Fatalf("group %s: %+v", g.Name, c)
		}
		all.add(c.Counters)
	}
	if all != r.LastMinute || all.Denied != 11 || all.Limited != 2 || all.Errors != 1 || all.TooLarge != 1 || all.NotFound != 1 || r.Peak != 16 || r.Active != 0 {
		t.Fatalf("groups %+v, report %+v, peak %d", all, r.LastMinute, r.Peak)
	}
	auth := r.Groups[login].LastMinute
	if auth.BySource != 1 || auth.Denied != 10 || r.Groups[api].LastMinute.ByHandler != 1 {
		t.Fatal(auth, r.Groups[api])
	}
	pending, total, logins := m.sample(now.Unix())
	if total != all || logins != auth.Counters || pending[now.Unix()/3600%2].Counters != all {
		t.Fatal(total, logins, pending)
	}
	*now = now.Add(time.Second)
	perform(m, peer, "/health", 200)
	r = m.Snapshot()
	if r.Peak != 1 || r.LastMinute.Requests != 2 || r.LastMinute.Limited != 0 || r.Groups[login].LastMinute != (WindowStats{}) || r.Groups[api].LastMinute.ByHandler != 0 || r.Groups[login].Limited != 1 || r.Groups[api].Limited != 1 {
		t.Fatal(r.Groups)
	}
	pending, total, logins = m.sample(now.Unix())
	if logins != (Counters{}) || total != r.LastMinute || pending[now.Unix()/3600%2].Requests != 1 {
		t.Fatal(total, logins, pending)
	}
}

func TestTrafficPausedStillCountsGlobalAndHandlerLimits(t *testing.T) {
	m, _ := fixedClock()
	m.settings.Paused = true
	for range policies[login].totalBurst {
		perform(m, "192.0.2.9:33", "/api/v1/auth/login", 429)
	}
	perform(m, "192.0.2.9:33", "/api/v1/auth/login", 204)
	v := m.Snapshot().Groups[login].LastMinute
	if v.BySource != 0 || v.ByConcurrency != 0 || v.ByRate != 1 || v.ByHandler != int64(policies[login].totalBurst) || v.Requests != v.Limited {
		t.Fatal(v)
	}
}

func TestTrafficSourceWindow(t *testing.T) {
	m, now := fixedClock()
	// Keep a reference window for each source, including gaps and tied ranks.
	var history [7][minutes]Counters
	for j := 0; j < 3*minutes; j++ {
		*now = now.Add(time.Minute)
		for id := range history {
			n := (id + j) % 4
			if id < 2 {
				n = 2
			}
			if id == 2 && j%8 != 0 {
				n = 0
			}
			col := &history[id][j%minutes]
			*col = Counters{}
			for i := 0; i < n; i++ {
				s, d := m.begin(sourceID{byte(id)}, service)
				m.finish(s, service, d, 403, 17, 26)
				col.add(Counters{Requests: 1, Denied: 1, Received: 17, Sent: 26})
			}
		}
		var want [7]Counters
		for i := range history {
			for _, c := range history[i] {
				want[i].add(c)
			}
		}
		got := m.Snapshot().Sources
		if len(got) != 5 {
			t.Fatal(got)
		}
		for _, v := range got {
			best := 0
			for i := range want {
				if want[i].Requests > want[best].Requests {
					best = i
				}
			}
			if v.ID != fmt.Sprintf("%02x0000000000", best) || v.Counters != want[best] {
				t.Fatalf("minute %d: got %+v, want source %d %+v", j, v, best, want[best])
			}
			want[best] = Counters{}
		}
	}
}

func TestTrafficLongRequest(t *testing.T) {
	m, now := fixedClock()
	s, decision := m.begin(sourceID{1}, service)
	*now = now.Add(16 * time.Minute)
	perform(m, "192.0.2.1:42", "/health", 200)
	m.finish(s, service, decision, 200, 40, 73)
	if v := m.Snapshot(); len(v.Sources) != 2 || v.LastMinute.Requests != 2 || v.LastMinute.Sent != 73 || v.Partial {
		t.Fatal(v.Sources, v.LastMinute)
	}
	for i := range maxSources {
		if len(m.sources) == maxSources {
			break
		}
		src, d := m.begin(sourceID{2, byte(i), byte(i >> 8)}, service)
		m.finish(src, service, d, 200, 1, 1)
	}
	s, decision = m.begin(sourceID{3}, service)
	*now = now.Add(16*time.Minute + 59*time.Second)
	m.finish(s, service, decision, 200, 64, 100)
	if v := m.Snapshot(); !v.Partial || len(v.Sources) != 0 || v.LastMinute.Requests != 1 || v.Groups[service].LastMinute.Sent != 100 {
		t.Fatal(v.Sources, v.LastMinute)
	}

	*now = now.Add(14*time.Minute + time.Second)
	if v := m.Snapshot(); v.Partial || v.Groups[service].Requests != 0 {
		t.Fatal("overflow warning outlived the completed requests")
	}
}

func TestTrafficCommittedLimit(t *testing.T) {
	m, _ := fixedClock()
	r := httptest.NewRequest("GET", "/api/v1/test", nil)
	w := httptest.NewRecorder()
	func() {
		defer func() {
			if recover() != http.ErrAbortHandler {
				t.Fatal("missing abort")
			}
		}()
		m.Serve(w, r, r.Clone(r.Context()), func(out http.ResponseWriter, _ *http.Request, _ *http.Request) {
			out.WriteHeader(429)
			out.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		})
	}()
	v := m.Snapshot()
	if w.Code != 429 || !w.Flushed || v.Groups[api].LastMinute.ByHandler != 1 || v.LastMinute.Errors != 0 || v.LastMinute.Limited != 1 || v.Active != 0 {
		t.Fatal(w.Code, v.Groups[api])
	}
}
