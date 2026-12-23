package watchdog

import (
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-sdk/availability"
	"github.com/looksmm/AxottleV2-sdk/healthpolicy"
)

func TestAvailabilityScopeChangesAreNotRecoveries(t *testing.T) {
	now := time.Now()
	policy := healthpolicy.Default()
	s := State{}
	send := filterDelivery(t, &s)
	fail := availability.Reading{At: now.Unix(), Alarm: true, Failed: 3, Total: 1, Sample: availability.Sample{Code: "tcp"}}
	pass := availability.Reading{At: now.Unix(), OK: 1, Total: 1, Passed: 3, Sample: availability.Sample{Code: "ok"}}
	input := pathInput{signal: availability.Signal{Status: "incident", Title: "status"}, sources: map[string]availability.Reading{"west": fail, "east": pass}}
	scan := func() string {
		t.Helper()
		snap := Snapshot{Health: "healthy"}
		events := s.pathNotices(now, node{ID: "n", Name: "Edge"}, input, policy, &snap, map[string]string{"west": "West", "east": "East"})
		if (snap.Health == "degraded") != (input.signal.Status == "incident") {
			t.Fatal(snap)
		}
		return send("100", events)
	}
	if text := scan(); !strings.Contains(text, "West") {
		t.Fatal(text)
	}
	input.signal.Statistics = &availability.PeerStatistics{Sources: []string{"west"}, Total: 1}
	input.signal.Status = "ok"
	if text := scan(); text != "" || len(s.PathSources["n"]) != 0 {
		t.Fatal("spurious recovery", text)
	}
	if !input.sources["west"].Alarm {
		t.Fatal("mutated observation")
	}
	input.signal.Status = "incident"
	input.sources["east"] = fail
	input.sources["core"] = fail
	input.sources["xray"] = fail
	text := scan()
	if strings.Contains(text, "West") || !strings.Contains(text, "East") || !strings.Contains(text, "Xray") || !strings.Contains(text, "HTTPS с панели") {
		t.Fatal(text)
	}
	input.signal.Statistics = nil
	if text = scan(); !strings.Contains(text, "West") || strings.Contains(text, "East") {
		t.Fatal("expected one new alert", text)
	}
	if text = scan(); text != "" {
		t.Fatal("duplicate", text)
	}
}

func TestAggregateScopeChangeDoesNotSendFalseRecovery(t *testing.T) {
	now := time.Now()
	s := State{Paths: map[string]*problem{"n": {Confirmed: true, Delivered: true}}}
	signal := availability.Signal{Status: "ok", Statistics: &availability.PeerStatistics{Sources: []string{"a"}}}
	scan := func() []notice {
		return s.pathNotices(now, node{ID: "n"}, pathInput{signal: signal}, healthpolicy.Default(), &Snapshot{}, nil)
	}
	if events := scan(); len(events) != 0 || s.Paths["n"] != nil {
		t.Fatal("scope change produced a recovery")
	}
	signal.Status = "incident"
	if len(scan()) != 1 {
		t.Fatal("missing new incident")
	}
	s.Paths["n"].Delivered = true
	signal.Status = "ok"
	if events := scan(); len(events) != 1 || !events[0].recovery {
		t.Fatal("missing required recovery")
	}
}
