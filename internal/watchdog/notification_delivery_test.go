package watchdog

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-sdk/availability"
	"github.com/looksmm/AxottleV2-sdk/healthpolicy"
	"github.com/looksmm/AxottleV2/internal/regionprobe"
	"github.com/looksmm/AxottleV2/internal/telegram"
)

// Keep these tests offline. A different chat can have outstanding failures
// or recoveries, even after Watch reloads its state file.
func filterDelivery(t *testing.T, s *State) func(chat string, events []notice) string {
	t.Helper()
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	var text string
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		text += r.FormValue("text")
		w := httptest.NewRecorder()
		sendReceipt(w, r)
		return w.Result(), nil
	})
	file := filepath.Join(t.TempDir(), "state")
	return func(chat string, events []notice) string {
		t.Helper()
		text = ""
		m := Monitor{Token: "123:dummy", Chat: chat}
		if err := m.deliver(t.Context(), s, time.Now(), events, ""); err != nil {
			t.Fatal(err)
		}
		if err := s.save(file); err != nil {
			t.Fatal(err)
		}
		var err error
		*s, err = readState(file)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
}

func TestPathReceiptsOnUpgrade(t *testing.T) {
	for _, test := range []struct {
		name               string
		delivered, partial bool
	}{
		{"legacy-single-chat", true, false}, {"partial-delivery", false, true}, {"all-delivered", true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Now()
			id := telegram.Recipient{Chat: "100"}.ID()
			p := &problem{Confirmed: true, Delivered: test.delivered, Incident: Incident{Title: "previous title", Since: now}}
			if test.partial {
				p.Reached = map[string]bool{id: true}
			}
			s := State{Paths: map[string]*problem{"n": p}}
			send := filterDelivery(t, &s)
			fail := availability.Reading{At: now.Unix(), Alarm: true, Failed: 3, Total: 1}
			view := pathInput{signal: availability.Signal{Status: "incident", Title: "changed summary", Since: now.Unix()},
				sources: map[string]availability.Reading{"xray": fail, "core": fail, "west": fail}}
			policy := healthpolicy.Default()
			policy.RepeatPaths = true
			cycle := func(chat string) string {
				t.Helper()
				var report Snapshot
				events := s.pathNotices(now, node{ID: "n", Name: "Target"}, view, policy, &report, map[string]string{"west": "West", "east": "East"})
				if len(report.Incidents) != 1 || report.Health != "degraded" || !strings.Contains(report.Incidents[0].Title, view.signal.Title) {
					t.Fatal(report)
				}
				return send(chat, events)
			}
			for range 2 {
				if got := cycle("100"); got != "" {
					t.Fatal("duplicate after upgrade", got)
				}
			}
			if !test.delivered {
				got := cycle("101")
				for _, label := range []string{"Xray", "HTTPS с панели", "West"} {
					if strings.Count(got, label) != 1 {
						t.Fatal("missing source", got)
					}
				}
				if got := cycle("101"); got != "" {
					t.Fatal("duplicate after retry", got)
				}
			}
			view.sources["east"] = fail
			got := cycle("100")
			if !strings.Contains(got, "East") || strings.Contains(got, "West") || strings.Contains(got, "Xray") {
				t.Fatal("new source", got)
			}
			view.rules = []muteRule{{Source: "peer:east"}}
			if got := cycle("100"); got != "" {
				t.Fatal("activation is not recovery", got)
			}
			view.rules = nil
			if got := cycle("100"); !strings.Contains(got, "East") || strings.Contains(got, "West") {
				t.Fatal("expected current alarm after expiry", got)
			}
			if got := cycle("100"); got != "" {
				t.Fatal("duplicate after expiry", got)
			}
		})
	}
}

func TestPathFiltersDoNotAffectOtherSources(t *testing.T) {
	now := time.Now()
	fail := availability.Reading{At: now.Unix(), Alarm: true, Failed: 3, Total: 1}
	pass := availability.Reading{At: now.Unix(), OK: 1, Total: 1, Passed: 3}
	input := pathInput{signal: availability.Signal{Status: "incident", Title: "full snapshot"}, sources: map[string]availability.Reading{"xray": fail, "core": fail, "west": fail, "east": fail}, rules: []muteRule{{Source: "core"}, {Source: "peer:west"}}}
	s := State{}
	send := filterDelivery(t, &s)
	cycle := func(chat string) string {
		var snap Snapshot
		events := s.pathNotices(now, node{ID: "n", Name: "Target"}, input, healthpolicy.Default(), &snap, map[string]string{"east": "East", "west": "West"})
		if input.signal.Status == "incident" && (len(snap.Incidents) != 1 || snap.Health != "degraded" || !strings.Contains(snap.Incidents[0].Title, "full snapshot")) {
			t.Fatal(snap)
		}
		return send(chat, events)
	}
	got := cycle("100")
	if !strings.Contains(got, "East") || !strings.Contains(got, "Xray") || strings.Contains(got, "West") || strings.Contains(got, "HTTPS с панели") {
		t.Fatal(got)
	}
	input.sources["core"] = pass
	input.sources["west"] = pass
	delete(input.sources, "east")
	if got := cycle("100"); got != "" {
		t.Fatal("missing observation", got)
	}
	input.rules = nil
	input.sources["east"] = availability.Reading{At: now.Unix(), OK: 1, Total: 1, Passed: 1, Alarm: true}
	if got := cycle("100"); got != "" {
		t.Fatal("early recovery", got)
	}
	input.sources["east"] = pass
	got = cycle("100")
	if !strings.Contains(got, "East") || !strings.Contains(got, "восстановлен") || strings.Contains(got, "West") || strings.Contains(got, "HTTPS с панели") {
		t.Fatal(got)
	}
	input.sources["xray"] = pass
	input.signal.Status = "ok"
	got = cycle("100")
	if !strings.Contains(got, "Xray") || !strings.Contains(got, "восстановлен") {
		t.Fatal(got)
	}
	if got := cycle("101"); got != "" {
		t.Fatal("wrong recipient", got)
	}
}

func TestProbeSelection(t *testing.T) {
	for _, source := range []string{"iwtsy", "latencylab"} {
		t.Run(source, func(t *testing.T) {
			s := State{}
			send := filterDelivery(t, &s)
			v := probeInput{id: "p/n:443", port: 443, source: source, name: "Target", provider: map[string]string{"iwtsy": "IWTSY", "latencylab": "LatencyLab"}[source], alert: true, recent: true,
				result: regionprobe.Result{Status: "partial", Total: 3, OK: 1, Complete: true, Sites: []regionprobe.Site{{ID: "a", Name: "One", Region: "East"}, {ID: "b", Name: "Two", Region: "West"}, {ID: "c", Name: "Three", Region: "West", OK: true}}}}
			cycle := func() string { return send("100", s.endpointNotices([]probeInput{v})) }
			v.rules = []muteRule{{Source: source, Port: 443, Site: "a"}}
			got := cycle()
			if !strings.Contains(got, "успешно 1 из 2") || strings.Contains(got, "One") || !strings.Contains(got, "Two") {
				t.Fatal(got)
			}
			if got := cycle(); got != "" {
				t.Fatal(got)
			}
			v.rules = nil
			if got := cycle(); !strings.Contains(got, "успешно 1 из 3") || !strings.Contains(got, "One") {
				t.Fatal(got)
			}
			if got := cycle(); got != "" {
				t.Fatal(got)
			}
			v.rules = []muteRule{{Source: source, Port: 443, Region: "West"}, {Source: source, Port: 443, Region: "East"}}
			if got := cycle(); got != "" {
				t.Fatal("no sample", got)
			}
			v.rules = []muteRule{{Source: source, Port: 443, Region: "West"}}
			if got := cycle(); !strings.Contains(got, "успешно 0 из 1") || strings.Contains(got, "Two") {
				t.Fatal(got)
			}
			v.rules = []muteRule{{Source: source, Port: 443}}
			if got := cycle(); got != "" {
				t.Fatal("whole provider", got)
			}
			v.rules = []muteRule{{Source: source, Port: 8443}, {Source: "another", Port: 443}}
			if got := cycle(); !strings.Contains(got, "успешно 1 из 3") {
				t.Fatal("other port or provider", got)
			}
			v.result.Status = "ok"
			v.result.OK = 3
			v.result.Sites[0].OK = true
			v.result.Sites[1].OK = true
			v.result.Complete = false
			if got := cycle(); got != "" {
				t.Fatal("incomplete", got)
			}
			v.result.Complete = true
			if got := cycle(); !strings.Contains(got, "восстановлен") {
				t.Fatal(got)
			}
			if got := cycle(); got != "" {
				t.Fatal(got)
			}
		})
	}
}

func TestProbeReplacedFailure(t *testing.T) {
	for _, source := range []string{"iwtsy", "latencylab"} {
		t.Run(source, func(t *testing.T) {
			s := State{}
			send := filterDelivery(t, &s)
			v := probeInput{id: "p/n:443", port: 443, source: source, name: "Target", provider: map[string]string{"iwtsy": "IWTSY", "latencylab": "LatencyLab"}[source], alert: true, recent: true,
				result: regionprobe.Result{Status: "partial", Total: 3, OK: 1, Complete: true, Sites: []regionprobe.Site{{ID: "a", Name: "One"}, {ID: "b", Name: "Two", OK: true}, {ID: "c", Name: "Three"}}}}
			cycle := func() string { return send("100", s.endpointNotices([]probeInput{v})) }
			v.rules = []muteRule{{Source: source, Port: 443, Site: "c"}}
			if got := cycle(); !strings.Contains(got, "One") || !strings.Contains(got, "успешно 1 из 2") {
				t.Fatal(got)
			}
			v.rules = []muteRule{{Source: source, Port: 443, Site: "a"}}
			v.result.Sites[1].OK, v.result.Sites[2].OK = false, true
			if got := cycle(); !strings.Contains(got, "Two") || strings.Contains(got, "One") || !strings.Contains(got, "успешно 1 из 2") {
				t.Fatal(got)
			}
			if got := cycle(); got != "" {
				t.Fatal(got)
			}
		})
	}
}

func TestProbeFilterAmbiguity(t *testing.T) {
	for _, name := range []string{"missing", "duplicate", "same label", "provider incomplete", "wrong total", "wrong number of successes"} {
		t.Run(name, func(t *testing.T) {
			v := probeInput{provider: "IWTSY", source: "iwtsy", recent: true, alert: true, port: 443, rules: []muteRule{{Source: "iwtsy", Port: 443, Site: "a"}}, result: regionprobe.Result{Status: "unreachable", Total: 2, Complete: true, Sites: []regionprobe.Site{{ID: "a", Name: "One"}, {ID: "b", Name: "Two"}}}}
			switch name {
			case "missing":
				v.result.Sites[1].ID = ""
			case "duplicate":
				v.result.Sites[1].ID = "a"
			case "same label":
				v.result.Sites[1].Name = "one"
			case "provider incomplete":
				v.result.Complete = false
			case "wrong total":
				v.result.Total = 3
			case "wrong number of successes":
				v.result.Sites[1].OK = true
			}
			event, ok := v.notification(&problem{})
			if !ok || event.iwtsy == nil || event.iwtsy.total != v.result.Total {
				t.Fatal("lost original alert", event)
			}
			v.rules[0].Site = ""
			if _, ok := v.notification(&problem{}); ok {
				t.Fatal("whole-endpoint mute ignored")
			}
		})
	}
}

func TestProviderAlertNeedsConfirmation(t *testing.T) {
	for _, name := range []string{"IWTSY", "LatencyLab"} {
		var s State
		v := probeInput{id: "endpoint", name: "test", provider: name, port: 443, recent: true, result: regionprobe.Result{Status: "partial", Total: 3, OK: 1}}
		for range 4 {
			if len(s.endpointNotices([]probeInput{v})) != 0 {
				t.Fatal(name, "reused a single failure")
			}
		}
		v.alert = true
		if len(s.endpointNotices([]probeInput{v})) != 1 {
			t.Fatal(name, "lost confirmed failure")
		}
	}
}
