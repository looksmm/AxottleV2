package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"time"
)

// Agent rates are bytes/s despite their legacy suffix. Sum neither the
// directions nor the interfaces a second time. Two distinct consecutive
// samples are needed for a peak, and a sustained alert needs a full window.
const abuseInventory = `SELECT n.id,n.project_id,coalesce(a.id,''),coalesce(a.live,false),coalesce(a.capable,false),
 EXISTS(SELECT FROM node_suppressions s WHERE s.node_id=n.id AND s.state='active' AND s.revoked_at IS NULL
 AND s.suppress_abuse AND (s.expires_at IS NULL OR s.expires_at>now())),
 m.latest,coalesce(m.peak,0),coalesce(m.mean,0),coalesce(m.full_window,false),
 t.status,t.received_at,t.result_json
 FROM nodes n
 LEFT JOIN LATERAL (SELECT id,status='online' AND last_heartbeat_at>now()-interval '120 seconds' live,
 capabilities_json->>'can_read_conntrack_table'='true' capable FROM agents WHERE node_id=n.id AND role='node'
 ORDER BY last_heartbeat_at DESC NULLS LAST LIMIT 1) a ON true
 LEFT JOIN LATERAL (
 SELECT max(ts) latest,max(least(rate,previous)) FILTER(WHERE gap<=interval '75 seconds' AND gap>interval '0 seconds'
 AND ts>=now()-make_interval(secs=>$1+20)) peak,avg(rate) mean,
 count(DISTINCT ts)>=8 AND max(ts)-min(ts)>=interval '225 seconds' AND max(gap)<=interval '75 seconds' full_window
 FROM (SELECT ts,rate,ts-lag(ts) over w gap,lag(rate) over w previous FROM (
 SELECT ts,greatest(net_rx_bps,net_tx_bps)*8/1000000 rate FROM node_metrics
 WHERE node_id=n.id AND agent_id=a.id AND ts BETWEEN now()-interval '300 seconds' AND now()+interval '20 seconds'
 AND net_rx_bps BETWEEN 0 AND 1e13 AND net_tx_bps BETWEEN 0 AND 1e13) x WINDOW w AS(ORDER BY ts)) samples
 ) m ON true
 -- finished_at is supplied by the node. Bound freshness by the time Core
 -- created the job and accepted the result, regardless of node clock skew.
 LEFT JOIN LATERAL (SELECT status,updated_at AS received_at,result_json FROM agent_tasks
 WHERE node_id=n.id AND agent_id=a.id AND kind='conntrack.snapshot' AND created_by='axottle-abuse'
 AND created_at>now()-make_interval(secs=>$1*2+45) AND finished_at IS NOT NULL
 AND updated_at BETWEEN now()-make_interval(secs=>$1*2+30) AND now()+interval '30 seconds'
 ORDER BY created_at DESC,updated_at DESC LIMIT 1)t ON true
 WHERE n.status='active' AND n.management_mode='axottle_managed' ORDER BY n.id`

type abuseNode struct {
	ID       string       `json:"id"`
	Project  string       `json:"project"`
	Agent    string       `json:"-"`
	Online   bool         `json:"online"`
	Capable  bool         `json:"-"`
	Paused   bool         `json:"paused"`
	Rates    bool         `json:"rates"`
	Window   bool         `json:"window"`
	Peak     float64      `json:"peak_mbps"`
	Mean     float64      `json:"mean_mbps"`
	Snapshot string       `json:"snapshot"`
	Counts   *abuseCounts `json:"counts,omitempty"`
}
type abuseCounts struct {
	UDP     *int `json:"udp_dest_fanout,omitempty"`
	Total   *int `json:"tcp_udp_count,omitempty"`
	Mail    *int `json:"smtp_count,omitempty"`
	Ports   *int `json:"unique_ports,omitempty"`
	Partial bool `json:"partial,omitempty"`
}
type abuseRun struct {
	Revision string      `json:"revision"`
	At       time.Time   `json:"at"`
	Nodes    []abuseNode `json:"nodes"`
}

func collectAbuse(ctx context.Context, tx *sql.Tx, run *abuseRun, p abusePolicy) error {
	rows, e := tx.QueryContext(ctx, abuseInventory, p.Interval)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var n abuseNode
		var latest, received sql.NullTime
		var status sql.NullString
		var metrics []byte
		if e = rows.Scan(&n.ID, &n.Project, &n.Agent, &n.Online, &n.Capable, &n.Paused, &latest, &n.Peak, &n.Mean, &n.Window, &status, &received, &metrics); e != nil {
			return e
		}
		n.Rates = n.Online && !n.Paused && latest.Valid && run.At.Sub(latest.Time) <= 75*time.Second
		if !n.Rates {
			n.Window = false
			n.Peak = 0
			n.Mean = 0
		}
		switch {
		case !p.Connections:
			n.Snapshot = "off"
		case n.Paused:
			n.Snapshot = "paused"
		case !n.Online:
			n.Snapshot = "offline"
		case !n.Capable:
			n.Snapshot = "unsupported"
		case !received.Valid:
			n.Snapshot = "waiting"
		case status.String != "succeeded":
			n.Snapshot = "failed"
		default:
			var counts abuseCounts
			if json.Unmarshal(metrics, &counts) != nil || counts.UDP == nil || counts.Partial {
				n.Snapshot = "incomplete"
			} else {
				n.Counts = &counts
				n.Snapshot = "ok"
				if counts.Mail == nil || counts.Ports == nil || counts.Total == nil {
					n.Snapshot = "udp_only"
				}
			}
		}
		run.Nodes = append(run.Nodes, n)
	}
	return rows.Err()
}

type abuseHit struct {
	Kind, Title string
	Value       float64
	Threshold   int
}

func (n abuseNode) hits(p abusePolicy) []abuseHit {
	if !p.Enabled || n.Paused || !n.Online {
		return nil
	}
	var out []abuseHit
	if n.Rates && n.Peak >= float64(p.Peak) {
		out = append(out, abuseHit{"bandwidth_spike", "Пик скорости, Мбит/с", n.Peak, p.Peak})
	}
	if n.Rates && n.Window && n.Mean >= float64(p.Sustained) {
		out = append(out, abuseHit{"bandwidth_sustained", "Средняя скорость за 5 минут, Мбит/с", n.Mean, p.Sustained})
	}
	if c := n.Counts; p.Connections && c != nil && !c.Partial {
		check := func(key, title string, value *int, limit int) {
			if value != nil && *value >= limit {
				out = append(out, abuseHit{key, title, float64(*value), limit})
			}
		}
		check("connection_count", "Соединения TCP и UDP", c.Total, p.Total)
		check("udp_fanout", "Количество адресов и портов UDP", c.UDP, p.UDP)
		check("destination_ports", "Разные порты назначения", c.Ports, p.Ports)
		check("smtp_count", "Соединения с портами SMTP", c.Mail, p.Mail)
	}
	return out
}
func recordAbuse(ctx context.Context, tx *sql.Tx, n abuseNode, h abuseHit, telegram bool) error {
	// Operator review, never automatic sanctions. One event per open case,
	// plus a quiet period after the operator has closed it.
	var recent bool
	e := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM abuse_incidents WHERE detected_by='axottle-abuse' AND node_id=$1
 AND trigger_type=$2 AND (status='open' OR resolved_at>now()-interval '1 hour'))`, n.ID, h.Kind).Scan(&recent)
	if e != nil || recent {
		return e
	}
	id := randomHex(16)
	body := fmt.Sprintf("%s · %.1f при пороге %d. Общий показатель ноды. Требуется проверка.", h.Title, h.Value, h.Threshold)
	_, e = tx.ExecContext(ctx, `WITH opened AS (
 INSERT INTO abuse_incidents(id,node_id,title,summary,trigger_type,detected_by,evidence_json)
 VALUES($1,$2,$3,$4,$5,'axottle-abuse',jsonb_build_object('value',$6::numeric,'threshold',$7::int,'telegram',$8::boolean))
 RETURNING id,node_id,trigger_type), signal AS (
 INSERT INTO abuse_signals(source,node_id,signal_type,metric_json,threshold_json,incident_id)
 SELECT 'axottle-abuse',node_id,trigger_type,jsonb_build_object('value',$6::numeric),jsonb_build_object('threshold',$7::int),id FROM opened
 ), event AS (
 INSERT INTO abuse_incident_events(incident_id,actor,event_type,message) SELECT id,'axottle-abuse','opened',$3 FROM opened)
 INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,resource_name,summary,status,metadata_json)
 SELECT 'system','axottle-abuse','abuse.incident.opened','abuse_incident',id,$3,'Открыт инцидент Anti-abuse','ok',jsonb_build_object('node_id',node_id) FROM opened`,
		id, n.ID, h.Title, body, h.Kind, h.Value, h.Threshold, telegram)
	return e
}

func (p *AgentPlane) runAbuseMonitor(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		c, cancel := context.WithTimeout(ctx, 12*time.Second)
		if e := p.abuseCycle(c); e != nil && ctx.Err() == nil {
			log.Print("native-agent: anti-abuse check deferred")
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (p *AgentPlane) abuseCycle(ctx context.Context) error {
	tx, e := p.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var run abuseRun
	if e = tx.QueryRowContext(ctx, "SELECT clock_timestamp() FROM pg_advisory_xact_lock($1)", abuseLock).Scan(&run.At); e != nil {
		return e
	}
	cfg, e := loadAbuse(ctx, tx)
	policy := cfg.Policy
	if e != nil || !policy.Enabled {
		return e
	}
	run.Revision = cfg.Revision
	var due bool
	e = tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT FROM system_settings WHERE key='antiabuse.runtime'
 AND value_json->>'revision'=$1 AND updated_at>now()-make_interval(secs=>$2-1))`, cfg.Revision, policy.Interval).Scan(&due)
	if e != nil || !due {
		return e
	}
	if e = collectAbuse(ctx, tx, &run, policy); e != nil {
		return e
	}
	var wake []string
	for _, n := range run.Nodes {
		for _, hit := range n.hits(policy) {
			if e = recordAbuse(ctx, tx, n, hit, policy.Telegram); e != nil {
				return e
			}
		}
		if policy.Connections && n.Online && !n.Paused && n.Capable {
			// Only our own snapshot can satisfy this check. Expired leases
			// are picked up by leaseNextTask, so don't enqueue a duplicate.
			res, err := tx.ExecContext(ctx, `INSERT INTO agent_tasks(id,node_id,agent_id,kind,payload_json,created_by)
 SELECT $1,n.id,$3,'conntrack.snapshot','{"reason":"anti-abuse"}','axottle-abuse' FROM nodes n
 WHERE n.id=$2 AND n.status='active' AND n.management_mode='axottle_managed'
 AND NOT EXISTS (SELECT FROM agent_tasks WHERE node_id=$2 AND kind='conntrack.snapshot'
 AND created_by='axottle-abuse' AND (status IN ('pending','leased')
 OR (status='running' AND coalesce(lease_expires_at,updated_at+interval '15 minutes')>now())
 OR created_at>=now()-make_interval(secs=>$4-1))) FOR SHARE OF n`, randomHex(16), n.ID, n.Agent, policy.Interval)
			if err != nil {
				return err
			}
			if count, err := res.RowsAffected(); err != nil {
				return err
			} else if count > 0 {
				wake = append(wake, n.ID)
			}
		}
	}
	// Expire only this detector's evidence on closed cases. Preserve manual
	// decisions, old Engine data, open cases and other agents' diagnostics.
	if _, e = tx.ExecContext(ctx, `WITH expired AS (
 UPDATE abuse_incidents SET evidence_json='{}',summary='' WHERE detected_by='axottle-abuse' AND status<>'open'
 AND resolved_at<now()-make_interval(days=>$1) AND evidence_json<>'{}' RETURNING id)
 DELETE FROM abuse_signals WHERE source='axottle-abuse' AND incident_id IN (SELECT id FROM expired)`, policy.Days); e != nil {
		return e
	}
	raw, e := json.Marshal(run)
	if e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO system_settings(key,value_json,updated_at) VALUES('antiabuse.runtime',$1,now())
 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=now()`, raw)
	if e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	for _, node := range wake {
		p.NotifyTarget(node)
	}
	return nil
}
