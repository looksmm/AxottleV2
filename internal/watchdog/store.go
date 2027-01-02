package watchdog

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/looksmm/AxottleV2-sdk/healthpolicy"
	"github.com/looksmm/AxottleV2/internal/sitehealth"
	"time"
)

func inventory(ctx context.Context, tx *sql.Tx) ([]node, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,name,coalesce(agent_id,''),last_heartbeat_at,online,collect,paused,muted,busy,
 to_json(mutes),to_json(required),services,inbounds,warp,warp_action,overdue FROM axottle_watch.inventory ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var nodes []node
	for rows.Next() {
		var n node
		var heartbeat sql.NullTime
		var m, r, s, i, w, q []byte
		if err := rows.Scan(&n.ID, &n.Name, &n.AgentID, &heartbeat, &n.Online, &n.Collect, &n.Paused, &n.Muted, &n.Busy,
			&m, &r, &s, &i, &w, &n.WarpAction, &q); err != nil {
			return nil, err
		}
		n.Heartbeat = heartbeat.Time
		for _, field := range []struct {
			raw  []byte
			dest any
		}{{m, &n.Mutes}, {r, &n.Required}, {s, &n.Services}, {i, &n.Inbounds}, {w, &n.Warp}, {q, &n.Overdue}} {
			if len(field.raw) > 0 && json.Unmarshal(field.raw, field.dest) != nil {
				return nil, errors.New("invalid inventory field")
			}
		}
		nodes = append(nodes, n)
	}
	return nodes, rows.Err()
}

func inspect(ctx context.Context, tx *sql.Tx, now time.Time, n node, p probe, write bool, interval time.Duration, signals *sitehealth.Signals) ([]check, bool, error) {
	payload, err := json.Marshal(p.Payload)
	if err != nil {
		return nil, false, err
	}
	// Look up pending work separately so it cannot hide a finished check.
	// Core re-leases expired leases. Only lost running probes may be replaced
	// after 15 minutes. Compare the agent and payload AFTER the latest
	// completed request is selected: a changed probe must neither search
	// the entire history nor reuse an earlier result after a rollback.
	rows, err := tx.QueryContext(ctx, `(SELECT id,status,created_at,finished_at,result_json FROM axottle_watch.jobs
 WHERE node_id=$1 AND kind=$2 AND finished_at IS NULL
 AND (status IN ('pending','leased') OR (status='running' AND created_at>=now()-interval '15 minutes'))
 ORDER BY created_at DESC LIMIT 1)
 UNION ALL
 SELECT id,status,created_at,finished_at,result_json FROM (
   SELECT id,status,created_at,finished_at,result_json,agent_id,payload_json FROM axottle_watch.jobs
   WHERE node_id=$1 AND kind=$2 AND finished_at IS NOT NULL
   ORDER BY created_at DESC LIMIT 1
 ) AS latest WHERE agent_id=$4 AND payload_json=$3::jsonb`, n.ID, p.Kind, payload, n.AgentID)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var last, done job
	for rows.Next() {
		var j job
		var f sql.NullTime
		if err := rows.Scan(&j.ID, &j.Status, &j.Created, &f, &j.Result); err != nil {
			return nil, false, err
		}
		if f.Valid {
			j.Finished = f.Time
			done = j
		} else {
			last = j
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	checks := p.evaluateWithin(now, last, done, 2*interval+time.Minute)
	projectListener(signals, p, done, checks, 2*interval+time.Minute)
	if !write || n.Busy || last.ID != "" || !done.Created.IsZero() && now.Sub(done.Created) < interval-time.Second {
		return checks, false, nil
	}
	var id [16]byte
	rand.Read(id[:])
	_, err = tx.ExecContext(ctx, `INSERT INTO axottle_watch.jobs(id,node_id,kind,payload_json,created_by)
 VALUES ($1,$2,$3,$4::jsonb,'axottle-watch')`, "tk_"+hex.EncodeToString(id[:]), n.ID, p.Kind, payload)
	return checks, err == nil, err
}

type Summary struct {
	Nodes, Live, Services, Listeners, Warp, Psiphon, Enqueued, Overdue, Incidents int
	Sites, HealthySites                                                           int
	Origins, HealthyOrigins, PendingOrigins                                       int
	MissingSites                                                                  bool
}

func (s Summary) String() string {
	report := fmt.Sprintf("Агенты на связи %d/%d · службы подтверждены на %d нодах\nВходы Xray подтверждены на %d нодах · WARP %d · Psiphon %d\nПросроченные задачи %d · открытые проблемы %d",
		s.Live, s.Nodes, s.Services, s.Listeners, s.Warp, s.Psiphon, s.Overdue, s.Incidents)
	if s.Origins > 0 {
		report += fmt.Sprintf("\nSelfSteal · подтверждено %d/%d · ожидают результата %d", s.HealthyOrigins, s.Origins, s.PendingOrigins)
	}
	if s.MissingSites {
		return report + "\nПроверка сайтов HTTPS недоступна · требуется sites.sql"
	}
	if s.Sites > 0 {
		report += fmt.Sprintf("\nСайты HTTPS · успешно %d/%d", s.HealthySites, s.Sites)
	}
	return report
}

type Snapshot struct {
	Health, Services, Warp string
	Incidents              []Incident
}
type Incident struct {
	Key   string    `json:"key"`
	Title string    `json:"title"`
	Since time.Time `json:"since"`
}

func due(now, at time.Time, interval int) bool {
	// The ticker and the database transaction have slightly different start times.
	return at.IsZero() || at.After(now) || now.Sub(at) >= healthpolicy.Seconds(interval)-time.Second
}
func (s *State) scan(ctx context.Context, db *sql.DB, write bool, telegramReady bool) (Summary, []notice, error) {
	var summary Summary
	var changes []notice
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: !write})
	if err != nil {
		return summary, nil, err
	}
	defer tx.Rollback()
	var now time.Time
	// Serialize scheduling even if a second process is launched by hand.
	if write {
		var acquired bool
		if err = tx.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock(781624589706)").Scan(&acquired); err != nil || !acquired {
			return summary, nil, errors.New("watch lock unavailable")
		}
	}
	var installed bool
	if err = tx.QueryRowContext(ctx, `SELECT now(),EXISTS(SELECT FROM pg_attribute WHERE attrelid=to_regclass('axottle_watch.snapshot') AND attname='site_checks' AND NOT attisdropped)`).Scan(&now, &installed); err != nil {
		return summary, nil, err
	}
	var raw []byte
	err = tx.QueryRowContext(ctx, "SELECT value_json FROM axottle_watch.policy").Scan(&raw)
	if err != nil {
		return summary, nil, err
	}
	policy, err := healthpolicy.Default().Apply(raw, false)
	if err != nil {
		return summary, nil, err
	}
	s.Telegram = policy.Has("telegram") && telegramReady
	s.Running = policy.Scheduler
	var pathFilters bool
	finish := func() (Summary, []notice, error) {
		if write {
			tg := "disabled"
			if policy.Has("telegram") {
				tg = "configured"
				if !telegramReady {
					tg = "missing"
				} else if s.Retries > 0 {
					tg = "retry"
				}
			}
			delivering := s.Running && s.Telegram && s.Retries == 0
			payload, _ := json.Marshal(struct {
				healthpolicy.Runtime
				Filters bool `json:"notification_filters"`
			}{
				Runtime: healthpolicy.Runtime{TelegramRevision: s.TelegramRevision, Scheduler: s.Running, AtReach: s.ReachAt, AtService: s.ServiceAt, Count: summary.Nodes, OK: summary.Live, Failed: summary.Incidents, Pending: summary.Enqueued, Telegram: tg, ProbeTelegram: s.probeReady && delivering, AbuseTelegram: s.abuseReady && delivering},
				Filters: delivering && s.healthEnabled && pathFilters && s.probeFilters,
			})
			_, err = tx.ExecContext(ctx, `UPDATE axottle_watch.runtime SET updated_at=now(),value_json=$1 WHERE singleton`, payload)
			if err != nil {
				return summary, nil, err
			}
		}
		return summary, changes, tx.Commit()
	}
	if !s.Running {
		return finish()
	}
	summary.MissingSites = s.missingSites
	s.SkipReach = !due(now, s.ReachAt, policy.Reach)
	schedule := due(now, s.ServiceAt, policy.Service)
	if !s.SkipReach {
		s.ReachAt = now
	}
	if schedule {
		s.ServiceAt = now
	}
	nodes, err := inventory(ctx, tx)
	if err != nil {
		return summary, nil, err
	}
	signals, pathFilters, err := loadAvailability(ctx, tx)
	if err != nil {
		return summary, nil, err
	}
	active := map[string]bool{}
	names := make(map[string]string, len(nodes))
	for _, n := range nodes {
		names[n.ID] = n.Name
	}
	for _, n := range nodes {
		active[n.ID] = true
		observation := s.signals(n)
		if site := s.published[n.ID]; installed && site.local && site.agent != "" && site.agent == n.AgentID {
			n.Origin = &site.request
			summary.Origins++
		}
		checks, probes := n.plan(now)
		for _, p := range probes {
			extra, queued, err := inspect(ctx, tx, now, n, p, write && schedule, healthpolicy.Seconds(policy.Service), &observation)
			if err != nil {
				return summary, nil, fmt.Errorf("inspect: %w", err)
			}
			if queued {
				summary.Enqueued++
			}
			if p.Origin {
				if len(extra) == 0 {
					summary.PendingOrigins++
				} else if observation.Local.Current(now, s.Running).Status == "ok" {
					summary.HealthyOrigins++
				}
			}
			checks = append(checks, extra...)
		}
		snapshot, events := s.observe(now, n, checks, probes)
		events = append(events, s.pathNotices(now, n, signals[n.ID], policy, &snapshot, names)...)
		changes = append(changes, events...)
		if !n.Paused {
			if site, ok := s.Sites[n.ID]; ok {
				summary.Sites++
				if site.fresh(now) && site.Failure == "" {
					summary.HealthySites++
				}
			}
			summary.Nodes++
			summary.Overdue += len(n.Overdue)
			summary.Incidents += len(snapshot.Incidents)
			if n.live(now) {
				summary.Live++
			}
			if snapshot.Services == "healthy" {
				summary.Services++
			}
			for _, c := range checks {
				if !c.Failed {
					switch c.Key {
					case "listeners":
						summary.Listeners++
					case "warp":
						summary.Warp++
					case "psiphon":
						summary.Psiphon++
					}
				}
			}
		}
		if write {
			if err = saveSnapshot(ctx, tx, n.ID, snapshot, observation, installed); err != nil {
				return summary, nil, err
			}
		}
	}
	for id := range s.Paths {
		if !active[id] {
			delete(s.Paths, id)
		}
	}
	for id := range s.PathSources {
		if !active[id] {
			delete(s.PathSources, id)
		}
	}
	for id := range s.Nodes {
		if !active[id] {
			delete(s.Nodes, id)
		}
	}
	if write {
		if _, err := tx.ExecContext(ctx, `DELETE FROM axottle_watch.snapshot WHERE node_id NOT IN (SELECT id FROM axottle_watch.inventory)`); err != nil {
			return summary, nil, err
		}
	}
	return finish()
}
