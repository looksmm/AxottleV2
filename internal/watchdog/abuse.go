package watchdog

import (
	"context"
	"database/sql"
	"time"
)

// Reuse Watch's bounded Telegram batch, retry and durable delivery markers.
// Keep sent IDs across a temporary mute. Do not retain node names or evidence.
func (s *State) abuseNotices(ctx context.Context, db *sql.DB) ([]notice, bool) {
	var installed bool
	if db.QueryRowContext(ctx, "SELECT to_regclass('axottle_watch.abuse_alerts') IS NOT NULL").Scan(&installed) != nil || !installed {
		return nil, false
	}
	rows, e := db.QueryContext(ctx, "SELECT id,name,summary,opened_at FROM axottle_watch.abuse_alerts ORDER BY opened_at,id")
	if e != nil {
		return nil, false
	}
	defer rows.Close()
	if s.Abuse == nil {
		s.Abuse = map[string]*problem{}
	}
	for id, p := range s.Abuse {
		if p == nil || time.Since(p.Since) > 2*time.Hour {
			delete(s.Abuse, id)
		}
	}
	var out []notice
	for rows.Next() {
		var id, name, summary string
		var at time.Time
		if e = rows.Scan(&id, &name, &summary, &at); e != nil {
			return nil, false
		}
		p := s.Abuse[id]
		if p == nil {
			p = &problem{Incident: Incident{Since: at}}
			s.Abuse[id] = p
		}
		if !p.Delivered {
			out = append(out, notice{p: p, text: "⚠️ Anti-abuse · " + short(name) + "\n" + summary})
		}
	}
	if rows.Err() != nil {
		return nil, false
	}
	return out, true
}
