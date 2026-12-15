package watchdog

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

type iwtsySample struct {
	status        string
	passed, total int
	next          int64
}

// Use the same whole percentage for display and comparisons. A nonzero
// success count must never look like a total outage.
func (v iwtsySample) percent() int {
	if v.passed == 0 {
		return 0
	}
	if v.passed == v.total {
		return 100
	}
	return min(99, max(1, (100*v.passed+v.total/2)/v.total))
}

func (p *problem) rememberIWTSY(id string, percent int) {
	if p.IWTSY == nil {
		p.IWTSY = make(map[string]int)
	}
	p.IWTSY[id] = percent
}

func (v iwtsySample) message(p *problem, id, label string) string {
	current := v.percent()
	before, known := p.IWTSY[id]
	recovery := v.status == "ok"
	if p.Reached[id] && !recovery {
		if !known {
			// Earlier versions stored a receipt without a percentage.
			// Seed it once without repeating the incident on upgrade.
			p.rememberIWTSY(id, current)
			return ""
		}
		delta := current - before
		if delta == 0 || (delta > -10 && delta < 10 && current != 0 && before != 0) {
			return ""
		}
	} else if !p.Reached[id] && p.LastHealthy > 0 {
		before, known = p.LastHealthy, true
	}
	title := "🔴 " + label + " · Доступность снизилась"
	switch {
	case recovery:
		title = "✅ " + label + " · Доступ восстановлен"
	case v.status == "closed":
		title = "🔴 " + label + " · Порт закрыт"
	case current == 0:
		title = "🔴 " + label + " · Нет доступа"
	case known && current > before:
		title = "🟡 " + label + " · Доступность улучшилась"
	case !known:
		title = "⚠️ " + label + " · Частичная доступность"
	}
	rate := fmt.Sprintf("%d%%", current)
	if known {
		rate = fmt.Sprintf("%d%% → %d%% (%+d п. п.)", before, current, current-before)
	}
	body := fmt.Sprintf("%s\nДоступность %s · успешно %d из %d", title, rate, v.passed, v.total)
	if minutes := (v.next - time.Now().Unix() + 59) / 60; minutes > 0 {
		if minutes%60 == 0 {
			body += fmt.Sprintf("\nСледующая проверка через %d ч", minutes/60)
		} else {
			body += fmt.Sprintf("\nСледующая проверка через %d мин", minutes)
		}
	}
	return body
}

func iwtsyNotice(p *problem, label string, v iwtsySample) (notice, bool) {
	if v.total < 1 || v.total > 100000 || v.passed < 0 || v.passed > v.total {
		return notice{}, false
	}
	switch v.status {
	case "ok":
		p.LastHealthy = v.percent()
		if !p.notified() {
			return notice{}, false
		}
	case "closed", "partial", "unreachable":
		// IWTSY reports the first fresh failure even with an older Core.
	default:
		// Cached results and provider failures cannot advance the baseline.
		return notice{}, false
	}
	return notice{p: p, text: label, recovery: v.status == "ok", iwtsy: &v}, true
}

func (s *State) probeNotices(ctx context.Context, db *sql.DB) ([]notice, bool) {
	var installed bool
	if db.QueryRowContext(ctx, "SELECT to_regclass('axottle_watch.probe_alerts') IS NOT NULL").Scan(&installed) != nil || !installed {
		return nil, false
	}
	// Older installations may still have the view without next_check.
	rows, err := db.QueryContext(ctx, `SELECT id,name,provider,port,status,passed,total,alert,recent,muted,
 coalesce((to_jsonb(a)->>'next_check')::bigint,0) FROM axottle_watch.probe_alerts a ORDER BY id`)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	next := map[string]*problem{}
	var notices []notice
	for rows.Next() {
		var id, node, provider, port, status string
		var ok, total int
		var due int64
		var alert, recent, muted bool
		if rows.Scan(&id, &node, &provider, &port, &status, &ok, &total, &alert, &recent, &muted, &due) != nil {
			return nil, false
		}
		p := s.Probes[id]
		if p == nil {
			p = &problem{}
		}
		next[id] = p
		if !recent || muted {
			continue
		}
		label := fmt.Sprintf("%s · %s · TCP %s", short(node), provider, port)
		if provider == "IWTSY" {
			if change, send := iwtsyNotice(p, label, iwtsySample{status, ok, total, due}); send {
				notices = append(notices, change)
			}
		} else if status == "ok" && p.notified() {
			notices = append(notices, notice{p: p, text: "✅ " + label + "\nДоступ восстановлен", recovery: true})
		} else if alert && !p.Delivered {
			why := map[string]string{"closed": "Порт закрыт", "unreachable": "Нет доступа", "partial": "Частичная доступность"}[status]
			if why != "" {
				notices = append(notices, notice{p: p, text: fmt.Sprintf("⚠️ %s\n%s · успешно %d из %d", label, why, ok, total)})
			}
		}
	}
	if rows.Err() != nil {
		return nil, false
	}
	s.Probes = next
	return notices, true
}
