package watchdog

import (
	"context"
	"database/sql"
	"fmt"
)

func (s *State) probeNotices(ctx context.Context, db *sql.DB) ([]notice, bool) {
	var installed bool
	if db.QueryRowContext(ctx, "SELECT to_regclass('axottle_watch.probe_alerts') IS NOT NULL").Scan(&installed) != nil || !installed {
		return nil, false
	}
	rows, err := db.QueryContext(ctx, "SELECT id,name,provider,port,status,passed,total,alert,recent,muted FROM axottle_watch.probe_alerts ORDER BY id")
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	next := map[string]*problem{}
	var notices []notice
	for rows.Next() {
		var id, node, provider, port, status string
		var ok, total int
		var alert, recent, muted bool
		if rows.Scan(&id, &node, &provider, &port, &status, &ok, &total, &alert, &recent, &muted) != nil {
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
		if status == "ok" && p.notified() {
			notices = append(notices, notice{p, "✅ " + label + "\nДоступ восстановлен", true})
		} else if alert && !p.Delivered {
			why := map[string]string{"closed": "Порт закрыт", "unreachable": "Нет доступа", "partial": "Частичная доступность"}[status]
			if why != "" {
				notices = append(notices, notice{p, fmt.Sprintf("⚠️ %s\n%s · успешно %d из %d", label, why, ok, total), false})
			}
		}
	}
	if rows.Err() != nil {
		return nil, false
	}
	s.Probes = next
	return notices, true
}
