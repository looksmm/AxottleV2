package watchdog

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2/internal/regionprobe"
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
		// Only confirmed failures reach delivery. Keep per-chat change thresholds.
	default:
		// Cached results and provider failures cannot advance the baseline.
		return notice{}, false
	}
	return notice{p: p, text: label, recovery: v.status == "ok", iwtsy: &v}, true
}

type probeInput struct {
	id, name, provider, source string
	port                       int
	due                        int64
	alert, recent, muted       bool
	result                     regionprobe.Result
	rules                      []muteRule
}

// Read the complete batch before touching receipts. If an optional view or
// rule fails, the same tick can still use the original, unfiltered alerts.
type queryDB interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readProbes(ctx context.Context, db queryDB, detailed bool) ([]probeInput, bool) {
	const base = `SELECT id,name,provider,port,status,passed,total,alert,recent,muted,
 coalesce((to_jsonb(a)->>'next_check')::bigint,0),`
	query := base + ` '',NULL::jsonb,false,NULL::jsonb FROM axottle_watch.probe_alerts a ORDER BY id`
	if detailed {
		query = base + ` source,rules,coalesce(complete='true'::jsonb,false),sites FROM axottle_watch.notification_probes a ORDER BY id`
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	var out []probeInput
	for rows.Next() {
		var v probeInput
		var sites, rules []byte
		r := &v.result
		if rows.Scan(&v.id, &v.name, &v.provider, &v.port, &r.Status, &r.OK, &r.Total, &v.alert, &v.recent, &v.muted,
			&v.due, &v.source, &rules, &r.Complete, &sites) != nil {
			return nil, false
		}
		if len(rules) > 0 && json.Unmarshal(rules, &v.rules) != nil {
			return nil, false
		}
		if len(sites) > 0 && json.Unmarshal(sites, &r.Sites) != nil {
			r.Complete = false
		}
		out = append(out, v)
	}
	return out, rows.Err() == nil
}

func (s *State) probeNotices(ctx context.Context, db queryDB) ([]notice, bool) {
	var installed, detailed bool
	s.probeFilters = false
	if db.QueryRowContext(ctx, `SELECT to_regclass('axottle_watch.probe_alerts') IS NOT NULL,
 to_regclass('axottle_watch.notification_probes') IS NOT NULL`).Scan(&installed, &detailed) != nil || !installed {
		return nil, false
	}
	rows, ok := readProbes(ctx, db, detailed)
	if detailed && !ok {
		rows, ok = readProbes(ctx, db, false)
		detailed = false
	}
	if !ok {
		return nil, false
	}
	s.probeFilters = detailed
	return s.endpointNotices(rows), true
}

func (s *State) endpointNotices(rows []probeInput) []notice {
	next := make(map[string]*problem, len(rows))
	var notices []notice
	for _, v := range rows {
		p := s.Probes[v.id]
		if p == nil {
			p = &problem{}
		}
		next[v.id] = p
		if !v.recent || v.muted {
			continue
		}
		if event, send := v.notification(p); send {
			notices = append(notices, event)
		}
	}
	s.Probes = next
	return notices
}

func (v probeInput) notification(p *problem) (notice, bool) {
	label := short(v.name) + " · " + v.provider + " · TCP " + strconv.Itoa(v.port)
	r := v.result
	siteIDs, regions := map[string]bool{}, map[string]bool{}
	for _, rule := range v.rules {
		if rule.Source != v.source || rule.Port != v.port {
			continue
		}
		switch {
		case rule.Site == "" && rule.Region == "":
			*p = problem{}
			return notice{}, false
		case rule.Site != "":
			siteIDs[rule.Site] = true
		default:
			regions[rule.Region] = true
		}
	}
	if r.Complete && r.Identifiable() {
		// Subtract matching points before computing percentages. A filtered
		// success cannot close an incident if the provider still reports it.
		var names []string
		excluded, failed := map[string]bool{}, map[string]bool{}
		var hidden, revealed, newFailure bool
		covered := 0
		for _, site := range r.Sites {
			if siteIDs[site.ID] || regions[site.Region] {
				excluded[site.ID] = true
				hidden = hidden || p.Failures[site.ID]
				r.Total--
				if site.OK {
					r.OK--
				}
				continue
			}
			if p.Failures[site.ID] {
				covered++
			}
			if !site.OK {
				failed[site.ID] = true
				names = append(names, short(site.Name))
				revealed = revealed || p.Excluded[site.ID]
				newFailure = newFailure || !p.Failures[site.ID]
			}
		}
		// If a newly muted point is replaced by a failing point in the
		// visible set, the same percentage can describe a different outage.
		if r.Status != "ok" && (revealed || hidden && newFailure) {
			*p = problem{}
		}
		p.Excluded = excluded
		if r.Total == 0 || (len(excluded) > 0 && len(failed) == 0 && r.Status != "ok") {
			*p = problem{Excluded: excluded}
			return notice{}, false
		}
		if r.Status == "ok" {
			// Exclusion or retirement is not evidence of recovery.
			if covered < len(p.Failures) {
				return notice{}, false
			}
		} else {
			p.Failures = failed
			if len(names) > 0 {
				slices.Sort(names)
				label += " · " + strings.Join(names[:min(len(names), 3)], ", ")
			}
		}
	} else if r.Status == "ok" && len(p.Failures) > 0 {
		return notice{}, false
	}
	// Core counts consecutive fresh provider results, not Monitor ticks.
	// Keep recovery independent of alert, which is cleared on success.
	if r.Status != "ok" && !v.alert {
		return notice{}, false
	}
	if v.provider == "IWTSY" {
		return iwtsyNotice(p, label, iwtsySample{r.Status, r.OK, r.Total, v.due})
	}
	if r.Status == "ok" && p.notified() {
		return notice{p: p, text: "✅ " + label + "\nДоступ восстановлен", recovery: true}, true
	}
	if v.alert && !p.Delivered {
		why := map[string]string{"closed": "Порт закрыт", "unreachable": "Нет доступа", "partial": "Частичная доступность"}[r.Status]
		if why != "" {
			return notice{p: p, text: fmt.Sprintf("⚠️ %s\n%s · успешно %d из %d", label, why, r.OK, r.Total)}, true
		}
	}
	return notice{}, false
}
