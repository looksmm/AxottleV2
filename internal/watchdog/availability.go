package watchdog

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"time"

	"github.com/looksmm/AxottleV2/internal/availability"
	"github.com/looksmm/AxottleV2/internal/healthpolicy"
)

func loadAvailability(ctx context.Context, tx *sql.Tx) (map[string]availability.Signal, error) {
	var installed bool
	if err := tx.QueryRowContext(ctx, "SELECT to_regclass('axottle_watch.availability') IS NOT NULL").Scan(&installed); err != nil || !installed {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,signal FROM axottle_watch.availability")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]availability.Signal{}
	for rows.Next() {
		var id string
		var raw []byte
		var v availability.Signal
		if err = rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if json.Unmarshal(raw, &v) == nil {
			out[id] = v
		}
	}
	return out, rows.Err()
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
