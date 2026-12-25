package watchdog

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func online(now time.Time) node {
	return node{ID: "test", Name: "test", AgentID: "a", Heartbeat: now, Online: true, Collect: true, Services: map[string]service{"axottle-agent.service": {"active", now}}}
}
func TestAssignedOnly(t *testing.T) {
	now := time.Now()
	n := online(now)
	n.Services["warp-svc.service"] = service{"absent", now}
	checks, probes := n.plan(now)
	s := State{}
	snap, events := s.observe(now, n, checks, probes)
	if snap.Health != "healthy" || len(probes) != 0 || len(events) != 0 {
		t.Fatal(snap, events)
	}
	n.Required = []string{"warp-svc.service", "axottle-psiphon.service"}
	checks, probes = n.plan(now)
	if len(probes) != 1 || !probes[0].Warp || !probes[0].Psiphon {
		t.Fatal(probes)
	}
	n.WarpAction = "warp.disconnect"
	_, probes = n.plan(now)
	if probes[0].Warp || !probes[0].Psiphon {
		t.Fatal(probes)
	}
	n.Paused = true
	checks, probes = n.plan(now)
	if len(checks)+len(probes) != 0 {
		t.Fatal("paused")
	}
	n.Paused = false
	checks, probes = n.plan(now.Add(heartbeatTTL))
	if len(probes) > 0 || len(checks) != 1 || !checks[0].Failed {
		t.Fatal(checks)
	}
}
func TestPortBindingOwnerAndFreshness(t *testing.T) {
	now := time.Now()
	n := online(now)
	n.Inbounds = []inbound{{"443", "0.0.0.0", "xhttp", nil}, {"443", "0.0.0.0", "xhttp", nil}}
	_, probes := n.plan(now)
	p := probes[0]
	b, _ := json.Marshal(p.Payload)
	if string(b) != `{"targets":[{"port":443,"protocol":"tcp"}]}` {
		t.Fatal(string(b))
	}
	j := job{ID: "j", Status: "succeeded", Created: now, Finished: now}
	for _, tc := range []struct {
		addr, owner string
		missing     bool
	}{
		{"[::]:443", "rw-core", false}, {"0.0.0.0:443", "xray", false}, {"127.0.0.1:443", "xray", true}, {"[::]:443", "nginx", true}, {"[::]:444", "xray", true},
	} {
		j.Result = json.RawMessage(`{"targets":[{"port":443,"protocol":"tcp","supported":true,"sockets":[{"local_addr":"` + tc.addr + `","owners":[{"process":"` + tc.owner + `"}]}]}]}`)
		checks := p.evaluate(now, job{}, j)
		if len(checks) != 2 || checks[1].Failed != tc.missing {
			t.Fatal(tc, checks)
		}
	}
	checks := p.evaluate(now.Add(resultTTL+time.Second), job{}, j)
	if len(checks) != 1 || !checks[0].Failed {
		t.Fatal("expired", checks)
	}
	checks = p.evaluate(now, job{ID: "pending", Created: now.Add(-4 * time.Minute)}, j)
	if len(checks) != 1 || !checks[0].Failed {
		t.Fatal("stalled", checks)
	}
}
func TestSuccessfulTaskCanFailBothTunnels(t *testing.T) {
	now := time.Now()
	p := probe{Kind: "warp.status", Warp: true, Psiphon: true}
	j := job{ID: "j", Status: "succeeded", Created: now, Finished: now, Result: json.RawMessage(`{"status":"unverified","installed":true,"psiphon":{"installed":true,"connected":false}}`)}
	c := p.evaluate(now, job{}, j)
	if len(c) != 3 || c[0].Failed || !c[1].Failed || !c[2].Failed {
		t.Fatal(c)
	}
}
func TestIncidentSequence(t *testing.T) {
	now := time.Now()
	s := State{}
	n := online(now)
	n.Required = []string{"docker.service"}
	n.Services["docker.service"] = service{"failed", now}
	observe := func() []notice {
		now = now.Add(30 * time.Second)
		n.Heartbeat = now
		c, p := n.plan(now)
		_, e := s.observe(now, n, c, p)
		return e
	}
	if len(observe())+len(observe()) != 0 {
		t.Fatal("one failed sample counted twice")
	}
	n.Services["docker.service"] = service{"failed", now}
	n.Muted = true
	if len(observe()) != 0 {
		t.Fatal("telegram mute ignored")
	}
	n.Muted = false
	e := observe()
	if len(e) != 1 || e[0].recovery {
		t.Fatal(e)
	}
	e[0].p.Delivered = true
	path := filepath.Join(t.TempDir(), "state")
	if err := s.save(path); err != nil {
		t.Fatal(err)
	}
	var err error
	s, err = readState(path)
	if err != nil || len(observe()) != 0 {
		t.Fatal("duplicate after restart", err)
	}
	n.Online = false
	if len(observe()) != 0 {
		t.Fatal("false recovery")
	}
	n.Online = true
	n.Heartbeat = now
	n.Services["docker.service"] = service{"active", now}
	e = observe()
	if len(e) != 1 || !e[0].recovery {
		t.Fatal(e)
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestTelegramSafeRetry(t *testing.T) {
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	m := Monitor{Token: "123:dummy", Chat: "100"}
	now := time.Now()
	s := &State{}
	p := &problem{}
	changes := []notice{{p: p, text: "hello"}}
	calls := 0
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return nil, errors.New(r.URL.String())
		}
		if r.Host != "api.telegram.org" || r.Method != "POST" || r.FormValue("chat_id") != "100" {
			t.Fatal("invalid destination")
		}
		w := httptest.NewRecorder()
		if calls == 2 {
			w.WriteString(`{"ok":false}`)
		} else {
			sendReceipt(w, r)
		}
		return w.Result(), nil
	})
	if err := m.deliver(t.Context(), s, now, changes, ""); err == nil || strings.Contains(err.Error(), m.Token) || p.Delivered {
		t.Fatal("token leak or dropped alert")
	}
	if m.deliver(t.Context(), s, now, changes, "") != nil || calls != 1 {
		t.Fatal("backoff")
	}
	if m.deliver(t.Context(), s, now.Add(time.Minute), changes, "") == nil || p.Delivered {
		t.Fatal("false ack")
	}
	if m.deliver(t.Context(), s, now.Add(3*time.Minute), changes, "") != nil || !p.Delivered {
		t.Fatal("delivery failed")
	}
}
func TestNewStalledJobWhileAnotherIsOpen(t *testing.T) {
	now := time.Now()
	s := State{}
	n := online(now)
	n.Overdue = []overdue{{Kind: "remnanode.install", Status: "running", Since: now.Add(-time.Hour)}}
	observe := func() []notice {
		now = now.Add(time.Second)
		c, p := n.plan(now)
		_, events := s.observe(now, n, c, p)
		return events
	}
	if len(observe()) != 0 {
		t.Fatal("unconfirmed incident")
	}
	e := observe()
	if len(e) != 1 {
		t.Fatal("missing initial alert")
	}
	e[0].p.Delivered = true
	n.Overdue = append(n.Overdue, overdue{Kind: "decoy.install", Status: "running", Since: now})
	if len(observe()) != 0 {
		t.Fatal("change not confirmed")
	}
	e = observe()
	if len(e) != 1 || !strings.Contains(e[0].text, "decoy.install") {
		t.Fatal("old task masked second failure")
	}
}

func TestWARPAndPsiphonRequireConsecutiveDistinctResults(t *testing.T) {
	now := time.Now()
	n := online(now)
	p := probe{Kind: "warp.status", Warp: true, Psiphon: true}
	var s State
	tick := func(id, status string, warp, psiphon bool, want int) {
		t.Helper()
		state := "unverified"
		if warp {
			state = "connected"
		}
		raw, _ := json.Marshal(map[string]any{"installed": true, "status": state, "psiphon": map[string]bool{"installed": true, "connected": psiphon}})
		checks := p.evaluate(now, job{}, job{ID: id, Status: status, Created: now, Finished: now, Result: raw})
		report, events := s.observe(now, n, checks, []probe{p})
		if len(report.Incidents) != want || want == 0 && (len(events) > 0 || report.Health == "degraded" || report.Warp == "degraded") {
			t.Fatalf("%s: %+v, notices %d", id, report, len(events))
		}
	}
	tick("one", "succeeded", false, false, 0)
	tick("one", "succeeded", false, false, 0)
	tick("absent", "failed", false, false, 0)
	tick("two", "succeeded", false, false, 0)
	tick("three", "succeeded", true, true, 0)
	tick("four", "succeeded", true, false, 0)
	tick("five", "succeeded", false, false, 1)
	tick("six", "succeeded", false, false, 2)
	tick("absent2", "failed", false, false, 2)
	tick("seven", "succeeded", true, true, 0)
}

func TestOverdueProbeRequiresAnotherObservation(t *testing.T) {
	now := time.Now()
	p := probe{Kind: "listener.inspect"}
	last := job{ID: "one", Created: now.Add(-4 * time.Minute)}
	check := func(d time.Duration) string { return p.evaluate(now.Add(d), last, job{})[0].Sample }
	if check(0) != check(30*time.Second) || check(0) == check(probeInterval) {
		t.Fatal("overdue confirmation must use probe intervals")
	}
}
