package watchdog

import (
	"testing"
	"time"
)

func TestScheduleAndHeartbeatSamples(t *testing.T) {
	now := time.Now()
	if !due(now, time.Time{}, 60) || due(now, now.Add(-30*time.Second), 60) || !due(now, now.Add(-60*time.Second), 60) {
		t.Fatal("reach schedule")
	}
	n := online(now)
	n.Online = false
	s := State{}
	tick := func(delta time.Duration, skip bool) int {
		s.SkipReach = skip
		at := now.Add(delta)
		checks, probes := n.plan(at)
		_, events := s.observe(at, n, checks, probes)
		return len(events)
	}
	if tick(0, false) != 0 || tick(30*time.Second, true) != 0 || tick(time.Minute, false) != 1 {
		t.Fatal("heartbeat confirmations ignored cadence")
	}
}
func TestProbeIntervalTTL(t *testing.T) {
	now := time.Now()
	p := probe{Kind: "warp.status"}
	j := job{ID: "first", Status: "succeeded", Result: []byte(`{"status":"connected"}`), Created: now.Add(-12 * time.Minute)}
	if p.evaluateWithin(now, job{}, j, 21*time.Minute)[0].Failed || !p.evaluateWithin(now, job{}, j, 3*time.Minute)[0].Failed {
		t.Fatal("incorrect expiry")
	}
}
