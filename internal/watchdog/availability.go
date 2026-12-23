package watchdog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/looksmm/AxottleV2-sdk/availability"
	"github.com/looksmm/AxottleV2-sdk/healthpolicy"
)

type muteRule struct {
	Source string `json:"source"`
	Port   int    `json:"port"`
	Site   string `json:"site_id"`
	Region string `json:"region"`
}

type pathInput struct {
	signal  availability.Signal
	sources map[string]availability.Reading
	rules   []muteRule
	relay   string
}

func loadAvailability(ctx context.Context, tx *sql.Tx) (map[string]pathInput, bool, error) {
	var installed, detailed bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass('axottle_watch.availability') IS NOT NULL,
 to_regclass('axottle_watch.notification_sources') IS NOT NULL`).Scan(&installed, &detailed); err != nil || !installed {
		return nil, false, err
	}
	if detailed {
		// A broken optional adapter must not abort the monitoring transaction.
		if _, err := tx.ExecContext(ctx, "SAVEPOINT watch_filters"); err != nil {
			return nil, false, err
		}
		data, err := readPaths(ctx, tx, "SELECT id,signal,sources,rules,coalesce(relay_port,'') FROM axottle_watch.notification_sources")
		if err == nil {
			return data, true, nil
		}
		if _, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT watch_filters"); err != nil {
			return nil, false, err
		}
	}
	data, err := readPaths(ctx, tx, "SELECT id,signal,NULL::jsonb,NULL::jsonb,'' FROM axottle_watch.availability")
	return data, false, err
}

func readPaths(ctx context.Context, tx *sql.Tx, query string) (map[string]pathInput, error) {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]pathInput{}
	for rows.Next() {
		var id string
		var raw, sources, rules []byte
		var v pathInput
		if err = rows.Scan(&id, &raw, &sources, &rules, &v.relay); err != nil {
			return nil, err
		}
		if len(sources) > 0 && json.Unmarshal(sources, &v.sources) != nil || len(rules) > 0 && json.Unmarshal(rules, &v.rules) != nil {
			return nil, errors.New("invalid Watch notification adapter")
		}
		if json.Unmarshal(raw, &v.signal) == nil {
			out[id] = v
		}
	}
	return out, rows.Err()
}

// Keep the full summary and its incident history even if every failing
// source is silenced. An absent, expired or inconclusive sample cannot
// confirm recovery of a previously reported source.
func (s *State) pathNotices(now time.Time, n node, data pathInput, policy healthpolicy.Policy, snapshot *Snapshot, names map[string]string) []notice {
	before := s.Paths[n.ID]
	// Use the worker's decision from the same observation as the verdict.
	// Removing a source from alerting is not a successful recovery.
	if stats := data.signal.Statistics; stats != nil {
		data.sources = maps.Clone(data.sources)
		for _, id := range stats.Sources {
			if id == "" || id == "core" || id == "xray" {
				continue
			}
			// A legacy receipt only identifies the destination. A change of
			// scope alone cannot prove that the old failing path recovered.
			if before != nil && data.signal.Status == "ok" && !before.Excluded[id] {
				if r, ok := data.sources[id]; !ok || r.Alarm || r.Stale || r.Total == 0 || r.OK < r.Total {
					delete(s.Paths, n.ID)
					before = nil
				}
			}
			delete(s.PathSources[n.ID], "peer:"+id)
			delete(data.sources, id)
		}
		if len(s.PathSources[n.ID]) == 0 {
			delete(s.PathSources, n.ID)
		}
	}
	// Legacy Watch has one receipt per destination for the entire ongoing
	// incident. Its summary can change between scans even when no alert is due.
	adopt := before != nil && before.notified() && data.signal.Status == "incident"
	legacy := s.path(now, n, data.signal, policy, snapshot)
	if n.Paused {
		delete(s.PathSources, n.ID)
		return nil
	}
	valid := func(key string, r availability.Reading) bool {
		return r.Total > 0 && r.OK >= 0 && r.OK <= r.Total && !r.Stale &&
			r.At <= now.Unix()+60 && now.Unix()-r.At <= availability.SourceTTL(key, policy)
	}
	alarm := false
	for key, r := range data.sources {
		if r.Alarm && valid(key, r) {
			alarm = true
		}
	}
	if len(data.sources) == 0 || (data.signal.Status == "incident" && !alarm) || (legacy != nil && legacy.recovery) {
		if legacy != nil {
			return []notice{*legacy}
		}
		return nil
	}
	if n.Muted || slices.Contains(n.Mutes, "availability") {
		return nil
	}
	if s.PathSources == nil {
		s.PathSources = map[string]map[string]*problem{}
	}
	open := s.PathSources[n.ID]
	if open == nil {
		open = map[string]*problem{}
		s.PathSources[n.ID] = open
	}
	muted := map[string]bool{}
	for _, r := range data.rules {
		if r.Port == 0 && r.Site == "" && r.Region == "" {
			muted[r.Source] = true
		}
	}
	var events []notice
	for _, key := range slices.Sorted(maps.Keys(data.sources)) {
		r := data.sources[key]
		source, title := key, ""
		switch key {
		case "core":
			title = "HTTPS с панели"
			if data.relay != "" {
				title = "Relay TCP/" + data.relay
			}
		case "xray":
			title = "Xray"
		default:
			source = "peer:" + key
			title = "HTTPS с ноды " + short(names[key])
		}
		if muted[source] {
			// A continuing incident after expiry gets exactly one fresh notice.
			delete(open, source)
			continue
		}
		if !valid(key, r) {
			continue
		}
		p := open[source]
		if !r.Alarm {
			if r.Failed == 0 && r.OK == r.Total && r.Passed >= policy.Recoveries {
				if p != nil && p.notified() {
					events = append(events, notice{p: p, text: "✅ " + short(n.Name) + " · " + title + " — доступ восстановлен", recovery: true})
				} else {
					delete(open, source)
				}
			}
			continue
		}
		if data.signal.Status != "incident" {
			continue
		}
		if p == nil {
			p = &problem{}
			if adopt {
				// Carry the aggregate receipts over once when upgrading Watch.
				p.Delivered = before.Delivered
				p.Reached = maps.Clone(before.Reached)
			}
			open[source] = p
		}
		if r.Passed > 0 {
			continue
		}
		if source == "xray" {
			title += fmt.Sprintf(" — %d из %d · затронуто Flow %d", r.OK, r.Total, r.Flows)
		} else {
			title += " — " + availability.Stage(r.Code)
		}
		rate := (100*r.OK + r.Total/2) / r.Total
		change := notice{p: p, text: "🔴 " + short(n.Name) + " · Сбой доступности\n" + title, rate: &rate}
		if policy.RepeatPaths {
			change.delta = max(1, policy.Delta)
		}
		events = append(events, change)
	}
	if adopt {
		before.Delivered = false
		before.Reached = nil
		before.Rates = nil
	}
	if len(open) == 0 {
		delete(s.PathSources, n.ID)
	}
	return events
}

func (s *State) path(now time.Time, n node, v availability.Signal, policy healthpolicy.Policy, snapshot *Snapshot) *notice {
	const key = "availability"
	if s.Paths == nil {
		s.Paths = map[string]*problem{}
	}
	if n.Paused {
		delete(s.Paths, n.ID)
		return nil
	}
	p := s.Paths[n.ID]
	muted := n.Muted || slices.Contains(n.Mutes, key)
	switch v.Status {
	case "incident":
		if p == nil {
			p = &problem{}
			s.Paths[n.ID] = p
		}
		at := time.Unix(v.Since, 0).UTC()
		if v.Since == 0 || at.After(now) {
			at = now
		}
		p.Incident = Incident{Key: key, Title: "Сбой доступности · " + v.Title, Since: at}
		p.Confirmed = true
		p.Excluded = nil
		if v.Statistics != nil {
			p.Excluded = make(map[string]bool, len(v.Statistics.Sources))
			for _, id := range v.Statistics.Sources {
				p.Excluded[id] = true
			}
		}
		snapshot.Health = "degraded"
		if !slices.Contains(n.Mutes, key) {
			snapshot.Incidents = append(snapshot.Incidents, p.Incident)
		}
		if !muted {
			// Watch reads the current policy on each scan. A cached signal can
			// still carry the previous threshold after an operator disables repeats.
			alert := &notice{p: p, rate: &v.Percent, text: "🔴 " + short(n.Name) + " · Сбой доступности\n" + v.Title}
			if policy.RepeatPaths {
				alert.delta = max(1, policy.Delta)
			}
			return alert
		}
	case "ok":
		if p != nil && p.notified() && !muted {
			return &notice{p: p, text: "✅ " + short(n.Name) + " · Доступность восстановлена\n" + v.Title, recovery: true}
		}
		delete(s.Paths, n.ID)
	default:
		if p != nil && p.Confirmed {
			if snapshot.Health == "healthy" {
				snapshot.Health = "unknown"
			}
			if !slices.Contains(n.Mutes, key) {
				snapshot.Incidents = append(snapshot.Incidents, Incident{Key: key, Title: "Нет свежих данных для подтверждения восстановления", Since: p.Since})
			}
		}
	}
	return nil
}
