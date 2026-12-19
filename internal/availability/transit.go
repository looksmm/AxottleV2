package availability

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/netip"
	"time"
)

// A CDN check has a fixed destination port, sends no application data and
// accepts only public numeric addresses from the project's managed exits.
func transitCheck(ctx context.Context, t Target, dial func(context.Context, string, string) (net.Conn, error)) Sample {
	started := time.Now()
	for attempt := 0; attempt < 2; attempt++ {
		c, e := dial(ctx, "tcp", net.JoinHostPort(t.IP, "2053"))
		if e == nil {
			c.Close()
			return Sample{Code: "ok", TCP: max(1, int(time.Since(started).Milliseconds()))}
		}
		if ctx.Err() != nil {
			return Sample{Code: "unknown"}
		}
	}
	return Sample{Code: "tcp", Elapsed: int(time.Since(started).Milliseconds())}
}

type TransitExit struct {
	ID      string
	Address string
}
type TransitResult struct {
	Name   string `json:"name"`
	IP     string `json:"address"`
	Active bool   `json:"active"`
	Code   string `json:"code"`
}

func (w Worker) CheckTransit(ctx context.Context, project, entry string, exits []TransitExit) ([]TransitResult, error) {
	if w.DB == nil || len(exits) < 1 || len(exits) > 8 {
		return nil, errors.New("Для проверки требуется от 1 до 8 разных выходов.")
	}
	var n Node
	n.State.Project = project
	n.ID = entry
	err := w.DB.QueryRowContext(ctx, `SELECT a.id,coalesce(a.capabilities_json->>'can_check_cdn_transit'='true',false),
 coalesce(a.status='online' AND a.last_heartbeat_at>now()-interval '2 minutes',false),`+suspended+`
 FROM nodes n JOIN agents a ON a.node_id=n.id WHERE n.id=$1 AND n.project_id=$2 AND `+managed+`
 AND n.domain_config_json->'yandex_cdn'->>'origin'=n.domain`, entry, project).Scan(&n.Agent, &n.Capable, &n.Live, &n.Paused)
	if err != nil || !n.Live || n.Paused {
		return nil, errors.New("Для проверки нужен доступный агент на входе CDN.")
	}
	if !n.Capable {
		return nil, errors.New("Обновите агент входа CDN для проверки выходов на TCP/2053.")
	}
	var targets []Target
	var results []TransitResult
	seen := map[string]bool{}
	for _, ex := range exits {
		var name string
		var t Target
		var active bool
		err = w.DB.QueryRowContext(ctx, `SELECT n.name,n.ip,lower(trim(trailing '.' from n.domain)),EXISTS(
   SELECT FROM node_config_contributions c CROSS JOIN LATERAL jsonb_array_elements(c.body_fragment_json->'inbounds') i
   WHERE c.node_id=n.id AND c.status='active' AND c.profile_role='transit' AND i->>'port'='2053' AND i->>'protocol'='vless'
   AND coalesce(i->>'listen','') NOT IN ('127.0.0.1','::1'))
   FROM nodes n WHERE n.id=$1 AND n.project_id=$2 AND `+managed, ex.ID, project).Scan(&name, &t.IP, &t.Host, &active)
		if err != nil || ex.ID == entry {
			return nil, errors.New("Проверьте назначение выходов CDN в проекте.")
		}
		if ip, e := netip.ParseAddr(ex.Address); e == nil && ip.Is6() {
			var known bool
			if w.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM node_ips WHERE node_id=$1 AND present AND NOT standby AND ip::text=$2)`, ex.ID, ip.String()).Scan(&known) != nil || !known {
				return nil, errors.New("Обновите данные об IPv6 выхода CDN.")
			}
			t.IP = ip.String()
		} else if ex.Address != t.IP {
			return nil, errors.New("Выберите конкретный IPv4 или IPv6 для проверки TCP/2053.")
		}
		if !t.Valid() || seen[t.IP] {
			return nil, errors.New("Проверьте публичные адреса выходов CDN.")
		}
		seen[t.IP] = true
		targets = append(targets, t)
		results = append(results, TransitResult{Name: name, IP: t.IP, Active: active})
	}
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	res, ok := w.run(ctx, n, Request{Transit: true, Targets: targets})
	if !ok || len(res.Samples) != len(results) {
		return nil, errors.New("Агент входа не подтвердил проверку TCP/2053. Повторите проверку.")
	}
	for i, x := range res.Samples {
		if x.Code != "ok" && x.Code != "tcp" {
			return nil, errors.New("Агент вернул неполные данные о выходах CDN.")
		}
		results[i].Code = x.Code
	}
	return results, nil
}

// AppliedTransit derives candidates exclusively from the active contribution.
// No endpoint supplied by an operator is passed to the agent.
func AppliedTransit(ctx context.Context, db *sql.DB, project, entry string) ([]TransitExit, error) {
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT n.id,peer->>'address'
 FROM node_config_contributions c JOIN connection_bundles b ON b.id=c.bundle_id AND b.project_id=$1 AND b.active_version_id=c.version_id
 CROSS JOIN LATERAL jsonb_array_elements(c.body_fragment_json->'outbounds') o
 CROSS JOIN LATERAL jsonb_array_elements(o#>'{settings,vnext}') peer
 JOIN node_config_contributions tr ON tr.bundle_id=c.bundle_id AND tr.version_id=c.version_id AND tr.status='active' AND tr.profile_role='transit'
 JOIN nodes n ON n.id=tr.node_id AND n.project_id=b.project_id
 WHERE c.node_id=$2 AND c.status='active' AND c.profile_role='entry' AND o->>'protocol'='vless' AND peer->>'port'='2053'
 AND (peer->>'address'=n.ip OR EXISTS(SELECT FROM node_ips i WHERE i.node_id=n.id AND i.present AND NOT i.standby AND i.ip::text=peer->>'address')) ORDER BY 1,2`, project, entry)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TransitExit
	for rows.Next() {
		var e TransitExit
		if err = rows.Scan(&e.ID, &e.Address); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
