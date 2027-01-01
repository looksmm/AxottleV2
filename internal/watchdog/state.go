package watchdog

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"
)

// Persist only transitions and short diagnostic labels. Never keep raw output.
type retry struct {
	At    time.Time
	Count int
}
type State struct {
	Sites            map[string]siteSample `json:",omitempty"`
	published        map[string]publishedSite
	missingSites     bool
	Backoff          map[string]retry    `json:",omitempty"`
	TelegramRevision string              `json:",omitempty"`
	Paths            map[string]*problem `json:",omitempty"`
	// Paths keeps the unfiltered incident for the dashboard. Each source
	// gets independent Telegram receipts, including after a Watch restart.
	PathSources        map[string]map[string]*problem `json:",omitempty"`
	Probes             map[string]*problem            `json:",omitempty"`
	probeReady         bool
	probeFilters       bool
	healthEnabled      bool
	Abuse              map[string]*problem `json:",omitempty"`
	abuseReady         bool
	ReachAt, ServiceAt time.Time
	SkipReach          bool `json:"-"`
	Telegram, Running  bool
	Nodes              map[string]map[string]*problem
	Database           *problem
	DatabaseGood       int `json:",omitempty"`
	RetryAt            time.Time
	Retries            int
	Announced          bool
}
type problem struct {
	Reached map[string]bool `json:",omitempty"`
	// Each Telegram chat/topic can have a different last successful delivery.
	Rates       map[string]int  `json:",omitempty"`
	IWTSY       map[string]int  `json:",omitempty"`
	LastHealthy int             `json:",omitempty"`
	Excluded    map[string]bool `json:",omitempty"`
	Failures    map[string]bool `json:",omitempty"`
	Incident
	Sample, Change, ChangeSample string
	Confirmed, Delivered         bool
}

func (p *problem) notified() bool { return p.Delivered || len(p.Reached) > 0 }

type notice struct {
	p        *problem
	text     string
	recovery bool
	iwtsy    *iwtsySample
	rate     *int
	delta    int
}

func (s *State) observe(now time.Time, n node, checks []check, probes []probe) (Snapshot, []notice) {
	report := Snapshot{Health: "unknown", Services: "unknown", Warp: "unknown", Incidents: []Incident{}}
	if n.Paused {
		delete(s.Nodes, n.ID)
		return report, nil
	}
	if s.Nodes == nil {
		s.Nodes = map[string]map[string]*problem{}
	}
	if s.Nodes[n.ID] == nil {
		s.Nodes[n.ID] = map[string]*problem{}
	}
	entries := s.Nodes[n.ID]
	var notices []notice
	expected := map[string]bool{"agent_offline": true, "queue": true}
	if sample, ok := s.Sites[n.ID]; ok {
		expected[siteKey] = true
		if sample.fresh(now) {
			checks = append(checks, check{siteKey, sample.Failure, sample.At.UTC().Format(time.RFC3339Nano), sample.Failure != ""})
		}
	} else {
		delete(entries, siteKey)
	}
	if n.Collect {
		expected["services"] = true
		expected["telemetry"] = true
	}
	if len(n.Inbounds) > 0 {
		expected["inventory"] = true
	}
	for _, p := range probes {
		expected["probe."+p.Kind] = true
		if p.Kind == "relay.inspect" && p.RelaySite {
			expected["probe.relay.site"] = true
		}
		if p.Kind == "listener.inspect" {
			expected["listeners"] = true
		}
		if p.Warp {
			expected["warp"] = true
		}
		if p.Psiphon {
			expected["psiphon"] = true
		}
	}
	if n.live(now) {
		// Retiring a workload is not evidence of recovery.
		for key := range entries {
			if !expected[key] {
				delete(entries, key)
			}
		}
	}
	healthy := map[string]bool{}
	for _, c := range checks {
		// A failed diagnostic is not a second tunnel measurement. Break
		// pending streaks without closing confirmed incidents or sending
		// recoveries on missing data.
		if c.Key == "probe.warp.status" && c.Failed {
			for _, key := range []string{"warp", "psiphon"} {
				if pending := entries[key]; pending != nil && !pending.Confirmed && !pending.notified() {
					delete(entries, key)
				}
			}
		}
		p := entries[c.Key]
		if s.SkipReach && c.Key == "agent_offline" {
			if !c.Failed && p == nil {
				healthy[c.Key] = true
			}
			continue
		}
		muted := n.Muted || slices.Contains(n.Mutes, c.Key)
		if !c.Failed {
			healthy[c.Key] = true
			if p != nil && p.notified() && !muted {
				notices = append(notices, notice{p: p, text: "✅ " + short(n.Name) + " · проверка снова проходит\nПрежняя проблема — " + p.Title, recovery: true})
			} else {
				delete(entries, c.Key)
			}
			continue
		}
		if p == nil || p.Sample == "" {
			p = &problem{Incident: Incident{Key: c.Key, Since: now}, Sample: c.Sample}
			entries[c.Key] = p
		} else if c.Sample != p.Sample {
			p.Confirmed = p.Confirmed || p.Title == c.Title
			p.Sample = c.Sample
		}
		// Do not let a long-lived incident hide a second stuck job or
		// a different failed service. Confirm the change independently.
		if p.Delivered && p.Title != c.Title {
			if p.Change != c.Title {
				p.Change, p.ChangeSample = c.Title, c.Sample
				continue
			}
			if p.ChangeSample == c.Sample {
				continue
			}
			p.Delivered = false
			p.Reached = nil
		}
		p.Change, p.ChangeSample = "", ""
		p.Title = c.Title
		if p.Confirmed && !p.Delivered && !muted {
			notices = append(notices, notice{p: p, text: "⚠️ " + short(n.Name) + " · " + p.Title})
		}
	}
	if healthy["services"] && healthy["telemetry"] {
		report.Services = "healthy"
	}
	if n.live(now) && !expected["warp"] {
		report.Warp = "unassigned"
	}
	if healthy["warp"] {
		report.Warp = "healthy"
	}
	if n.Collect && len(expected) == len(healthy) {
		report.Health = "healthy"
	}
	for k, p := range entries {
		if !p.Confirmed || healthy[k] {
			continue
		}
		report.Health = "degraded"
		if k == "services" || k == "telemetry" {
			report.Services = "degraded"
		}
		if k == "warp" && expected[k] {
			report.Warp = "degraded"
		}
		if !slices.Contains(n.Mutes, k) {
			report.Incidents = append(report.Incidents, p.Incident)
		}
	}
	slices.SortFunc(report.Incidents, func(a, b Incident) int { return strings.Compare(a.Key, b.Key) })
	return report, notices
}

func readState(file string) (State, error) {
	var s State
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil || json.Unmarshal(b, &s) != nil {
		return State{}, errors.New("cannot read watchdog state")
	}
	return s, nil
}

func (s State) save(file string) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err = os.WriteFile(file+".new", data, 0600); err != nil {
		return err
	}
	return os.Rename(file+".new", file)
}
