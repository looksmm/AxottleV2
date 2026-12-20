package availability

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/looksmm/AxottleV2/internal/healthpolicy"
)

const schema = `CREATE TABLE IF NOT EXISTS axottle_path_history(
 project_id text NOT NULL, node_id text NOT NULL, source text NOT NULL, ts bigint NOT NULL, reading jsonb NOT NULL,
 PRIMARY KEY (project_id,node_id,ts,source)
);
CREATE INDEX IF NOT EXISTS axottle_path_age ON axottle_path_history(ts)`

const managed = ` n.node_type<>'bot_runner' AND n.status='active' AND n.management_mode='axottle_managed' `

// null denotes a regular website. An unverified or detached relay gets an
// empty object so it cannot silently fall back to probing a website on 443.
const relayCheck = `CASE WHEN n.node_type='relay' THEN COALESCE((
 SELECT jsonb_build_object('port',r.port,'sni',r.server_name,'generation',(extract(epoch FROM r.updated_at)*1000000)::bigint)
 FROM core_tcp_relays r JOIN nodes b ON b.id=r.target_id AND b.project_id=n.project_id
 AND b.connection_id=n.connection_id AND b.status='active' AND b.node_type<>'relay'
 AND b.ip=r.target_ip AND lower(b.domain)=r.server_name
 WHERE r.node_id=n.id AND r.state='verified' AND r.listen_ip=n.ip AND r.port=n.node_port
 AND n.runtime_mode='systemd_relay' AND n.ssh_port<>r.port AND r.target_ip<>r.listen_ip
 ),'{}'::jsonb) ELSE 'null'::jsonb END`
const suspended = `EXISTS(SELECT FROM node_suppressions su WHERE su.node_id=n.id AND su.state='active' AND su.revoked_at IS NULL
 AND (su.expires_at IS NULL OR su.expires_at>now()) AND su.suppress_health)`

func Inventory(ctx context.Context, db *sql.DB, pid string) ([]Node, error) {
	rows, err := db.QueryContext(ctx, `SELECT n.id,n.name,coalesce(n.ip::text,''),lower(trim(trailing '.' from coalesce(n.domain,''))),
 coalesce(a.id,''),coalesce(a.capabilities_json->>'can_check_availability'='true',false),
 coalesce(a.status='online' AND a.last_heartbeat_at>now()-interval '2 minutes',false),`+suspended+`,
 coalesce(s.value_json,'{}'),coalesce(s.updated_at,'epoch'),`+relayCheck+`
 FROM nodes n LEFT JOIN LATERAL (SELECT id,status,last_heartbeat_at,capabilities_json FROM agents WHERE node_id=n.id
 ORDER BY last_heartbeat_at DESC NULLS LAST LIMIT 1) a ON true
 LEFT JOIN system_settings s ON s.key='availability.v1.'||n.id
 WHERE n.project_id=$1 AND `+managed+` ORDER BY n.name,n.id`, pid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Node{}
	for rows.Next() {
		var n Node
		var raw, binding []byte
		if err = rows.Scan(&n.ID, &n.Name, &n.IP, &n.Host, &n.Agent, &n.Capable, &n.Live, &n.Paused, &raw, &n.Updated, &binding); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(binding, &n.Relay); err != nil {
			return nil, err
		}
		if json.Unmarshal(raw, &n.State) != nil || n.State.Project != pid || n.State.Target != n.Target || n.State.Agent != n.Agent || n.State.Sources == nil || !n.Relay.equal(n.State.Relay) {
			n.State = State{Target: n.Target, Relay: n.Relay, Project: pid, Agent: n.Agent, Sources: map[string]Reading{}, Signal: Signal{Status: "unknown"}}
			n.Updated = time.Time{}
		}
		list = append(list, n)
	}
	return list, rows.Err()
}

type Event struct {
	Source string `json:"source"`
	Reading
}

// Older Core builds tested a relay as an ordinary website, using the
// listener's domain as SNI. Preserve the raw history but don't mix those
// samples with measurements of the actual bridge.
const validHistory = ` AND (source='xray' OR reading->>'revision' LIKE 'relay:%' OR
 NOT EXISTS (SELECT FROM nodes n WHERE n.project_id=$1 AND n.id=$2 AND n.node_type='relay')) `

func History(ctx context.Context, db *sql.DB, pid, id string) ([]Event, error) {
	rows, e := db.QueryContext(ctx, `SELECT source,reading FROM axottle_path_history WHERE project_id=$1 AND node_id=$2`+validHistory+`ORDER BY ts DESC,source LIMIT 400`, pid, id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var v Event
		var data []byte
		if rows.Scan(&v.Source, &data) != nil || json.Unmarshal(data, &v.Reading) != nil {
			return nil, errors.New("invalid history")
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// One aggregate per node per completed timer round, across active Flow
// revisions only. Multiple paths in one round are not independent failures.
func routes(ctx context.Context, db *sql.DB, pid string, p healthpolicy.Policy) (map[string]Reading, error) {
	rows, e := db.QueryContext(ctx, `SELECT p.node_id, floor(extract(epoch from max(p.checked_at)))::bigint,
 count(*) filter(where p.status='ok'),count(*) filter(where p.status in ('ok','failed')),
 count(distinct b.id) filter(where p.status='failed'),
 md5(string_agg(distinct b.active_version_id,',' order by b.active_version_id)),
 count(*) filter(where p.status not in ('ok','failed'))
 FROM connection_bundles b JOIN health_unit_status h ON h.connection_unit_id=b.id
 JOIN synthetic_probes p ON p.connection_unit_id=b.id AND p.checked_at=h.last_checked_at
 JOIN system_settings t ON t.key='health.tunnels.'||b.project_id
 WHERE b.project_id=$1 AND b.status NOT IN ('applying','archived') AND b.work_state NOT IN ('applying','archived')
 AND coalesce(t.value_json->>'running','false')<>'true'
 AND p.checked_at>=(t.value_json->>'at_tunnel')::timestamptz AND p.checked_at BETWEEN now()-make_interval(secs=>$2) AND now()
 AND p.probe_type='connection_path' AND p.details_json->>'source'='axottle_xray'
 AND p.details_json->>'active_revision'=b.active_version_id
 AND NOT EXISTS(SELECT FROM core_flow_apply_operations o WHERE o.flow_id=b.id AND o.project_id=b.project_id AND o.status='reconciliation_required')
 AND NOT EXISTS(SELECT FROM node_config_contributions c WHERE c.bundle_id=b.id AND c.status='active' AND c.applied_at>p.checked_at)
 GROUP BY p.node_id`, pid, int(p.TunnelTTL().Seconds()))
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := map[string]Reading{}
	for rows.Next() {
		var key string
		var r Reading
		var incomplete int
		if e = rows.Scan(&key, &r.At, &r.OK, &r.Total, &r.Flows, &r.Revision, &incomplete); e != nil {
			return nil, e
		}
		r.Code = "ok"
		if r.Total == 0 || incomplete > 0 && r.OK == r.Total {
			r.Code = "unknown"
			r.OK = 0
			r.Total = 0
		} else if r.OK < r.Total {
			r.Code = "tunnel"
		}
		out[key] = r
	}
	return out, rows.Err()
}

func save(ctx context.Context, db *sql.DB, n Node, changes []Event, revision string) error {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	_, rev, e := healthpolicy.Load(ctx, tx)
	if e != nil || rev != revision {
		return e
	}
	data, e := json.Marshal(n.State)
	if e != nil {
		return e
	}
	res, e := tx.ExecContext(ctx, `INSERT INTO system_settings(key,value_json,updated_at)
 SELECT 'availability.v1.'||n.id,$1,clock_timestamp() FROM nodes n
 WHERE n.id=$2 AND n.project_id=$3 AND coalesce(n.ip::text,'')=$4 AND lower(trim(trailing '.' from coalesce(n.domain,'')))=$5 AND `+managed+` AND NOT `+suspended+`
 AND coalesce((SELECT id FROM agents WHERE node_id=n.id ORDER BY last_heartbeat_at DESC NULLS LAST LIMIT 1),'')=$6
 AND (`+relayCheck+`)=coalesce($1::jsonb->'relay','null'::jsonb)
 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=excluded.updated_at`,
		data, n.ID, n.State.Project, n.IP, n.Host, n.Agent)
	if e != nil {
		return e
	}
	if count, _ := res.RowsAffected(); count == 0 {
		return nil
	}
	for _, v := range changes {
		raw, _ := json.Marshal(v.Reading)
		_, e = tx.ExecContext(ctx, `INSERT INTO axottle_path_history(project_id,node_id,source,ts,reading) VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, n.State.Project, n.ID, v.Source, v.At, raw)
		if e != nil {
			return e
		}
	}
	return tx.Commit()
}

type Bucket struct {
	Day    int64  `json:"day"`
	Source string `json:"source"`
	OK     int    `json:"ok"`
	Total  int    `json:"total"`
}

func Daily(ctx context.Context, db *sql.DB, pid, id string, days int) ([]Bucket, error) {
	rows, err := db.QueryContext(ctx, `SELECT ts/86400, CASE WHEN source IN ('core','xray') THEN source ELSE 'peers' END,
 sum((reading->>'ok')::int),sum((reading->>'total')::int)
 FROM axottle_path_history WHERE project_id=$1 AND node_id=$2 AND ts>=(extract(epoch from now())::bigint/86400-$3::bigint+1)*86400
 `+validHistory+`GROUP BY 1,2 ORDER BY 1,2`, pid, id, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Bucket{}
	for rows.Next() {
		var v Bucket
		if e := rows.Scan(&v.Day, &v.Source, &v.OK, &v.Total); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
