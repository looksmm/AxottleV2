package regionprobe

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/netip"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/healthstore"
)

// Each provider has an independent serial queue. Durable leases protect
// against overlapping workers and expire after a failed Core deployment.
func (s Service) Start(ctx context.Context) {
	for _, kind := range []string{IW, Lab} {
		go func() {
			for ctx.Err() == nil {
				delay := 15 * time.Second
				run, cancel := context.WithTimeout(ctx, 80*time.Second)
				did, err := s.tick(run, kind)
				cancel()
				if err != nil && ctx.Err() == nil {
					log.Printf("probe %s: scheduler storage unavailable", kind)
					delay = time.Minute
				} else if did {
					delay = 5 * time.Second
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
			}
		}()
	}
	go func() {
		for ctx.Err() == nil {
			// Never prune another provider's measurements.
			_, _ = s.DB.ExecContext(ctx, `DELETE FROM external_probe_results WHERE probe_type='axottle_endpoint_v1' AND checked_at<now()-interval '7 days'`)
			_, _ = s.DB.ExecContext(ctx, `DELETE FROM system_settings WHERE key LIKE 'probe.usage.%' AND updated_at < now()-interval '3 days'`)
			select {
			case <-ctx.Done():
				return
			case <-time.After(12 * time.Hour):
			}
		}
	}()
}

type job struct {
	record
	Target
}

func (s Service) claim(ctx context.Context, kind string) (*job, error) {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var locked bool
	if e = tx.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended($1,137))", "worker:"+kind).Scan(&locked); e != nil || !locked {
		return nil, e
	}
	rows, e := tx.QueryContext(ctx, `SELECT metadata_json FROM external_probe_providers WHERE status='enabled' AND type=$1 AND id LIKE 'probe-v1-%' ORDER BY updated_at,id FOR UPDATE`, kind)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	now := time.Now().Unix()
	var pick *job
	for rows.Next() {
		var raw []byte
		if e = rows.Scan(&raw); e != nil {
			return nil, e
		}
		var p record
		if json.Unmarshal(raw, &p) != nil || p.Kind != kind || !p.Policy.Enabled || !p.Policy.Consent || p.Readings == nil {
			continue
		}
		if p.Until > now {
			return nil, nil
		}
		if p.BlockedUntil > now || pick != nil {
			continue
		}
		var first int64
		for _, t := range p.Policy.Targets {
			next := p.Readings[t.key()].Next
			if next > now || pick != nil && next >= first {
				continue
			}
			pick = &job{p, t}
			first = next
		}
	}
	if e = rows.Err(); e != nil || pick == nil {
		return nil, e
	}
	h, _, e := healthstore.Load(ctx, tx)
	if e != nil || !h.Scheduler {
		return nil, e
	}
	pick.LeaseRevision = ""
	pick.Lease = rand.Text()
	pick.Until = now + 100
	if e = pick.save(ctx, tx); e != nil {
		return nil, e
	}
	return pick, tx.Commit()
}

func (s Service) current(ctx context.Context, j *job) string {
	var address string
	var paused bool
	err := s.DB.QueryRowContext(ctx, `SELECT ip, EXISTS (SELECT FROM node_suppressions WHERE node_id=$1 AND suppress_health AND state='active' AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at>now()))
 FROM nodes WHERE id=$1 AND project_id=$2 AND `+eligible+` AND EXISTS(SELECT FROM external_probe_providers WHERE id=$3 AND status='enabled' AND metadata_json->>'lease'=$4 AND (metadata_json->>'revision'=$5 OR metadata_json->>'lease_revision'=$5))`, j.Node, j.Project, j.id(), j.Lease, j.Revision).Scan(&address, &paused)
	if err != nil || address != j.Address || !validHost(address) {
		return "node_changed"
	}
	if paused {
		return "paused"
	}
	return ""
}
func resolve(ctx context.Context, address string) (string, error) {
	if ip, err := netip.ParseAddr(address); err == nil && public(ip) {
		return ip.String(), nil
	}
	addrs, e := net.DefaultResolver.LookupNetIP(ctx, "ip4", address+".")
	if e == nil && len(addrs) > 0 {
		for _, ip := range addrs {
			if !public(ip.Unmap()) {
				return "", ErrInvalid
			}
		}
		return addrs[0].Unmap().String(), nil
	}
	return "", ErrInvalid
}

func (s Service) reserve(ctx context.Context, j *job, w window) string {
	j.Account = &w
	j.AccountAt = time.Now().Unix()
	if *w.Used >= *w.Limit {
		return "account_limit"
	}
	if code := s.current(ctx, j); code != "" {
		return code
	}
	var charged int
	e := s.DB.QueryRowContext(ctx, `INSERT INTO system_settings(key,value_json) VALUES($1,jsonb_build_object('day',$2::text,'used',1))
 ON CONFLICT(key) DO UPDATE SET value_json=jsonb_build_object('day',$2::text,'used',
 CASE WHEN system_settings.value_json->>'day'=$2 THEN (system_settings.value_json->>'used')::integer+1 ELSE 1 END),updated_at=now()
 WHERE system_settings.value_json->>'day'<>$2 OR (system_settings.value_json->>'used')::integer<$3
 RETURNING (value_json->>'used')::int`, j.usage(), day(), j.Policy.Daily).Scan(&charged)
	if errors.Is(e, sql.ErrNoRows) {
		return "daily_limit"
	}
	if e != nil {
		return "quota_unknown"
	}
	return ""
}
func (s Service) execute(ctx context.Context, j *job) Result {
	if code := s.current(ctx, j); code != "" {
		return issue(code)
	}
	ip, e := resolve(ctx, j.Address)
	if e != nil {
		return issue("dns_error")
	}
	if j.Kind == IW {
		return s.http.iwtsy(ctx, ip, j.Port)
	}
	if s.Vault == nil || j.Hash == "" {
		return issue("key_rejected")
	}
	var spent bool
	e = s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM system_settings WHERE key=$1 AND value_json->>'day'=$2 AND (value_json->>'used')::integer >= $3)`, j.usage(), day(), j.Policy.Daily).Scan(&spent)
	if e != nil {
		return issue("quota_unknown")
	}
	if spent {
		return issue("daily_limit")
	}
	key, _, e := s.Vault.Get(ctx, j.secret())
	if e != nil || hash(string(key)) != j.Hash || !safeKey.Match(key) {
		return issue("key_rejected")
	}
	return s.http.lab(ctx, string(key), ip, j.Port, func(w window) string { return s.reserve(ctx, j, w) })
}

// Only the affected target becomes due early. It still goes through claim
// and execute, including the provider backoff, leases and quota checks.
func (r Reading) nextCheck(interval int) int64 {
	if r.Failures == 1 && r.Fresh == r.At {
		interval = min(interval, 4)
	}
	return r.At + int64(interval)*60
}

func (r Reading) update(at int64, interval int, res Result) Reading {
	// Count measurements at their source. A duplicated result or Watch
	// rereading the same row must not confirm an incident.
	if at < r.At {
		return r
	}
	r.Result = res
	r.At = at
	switch res.Status {
	case "ok":
		r.Failures = 0
		r.Alert = false
	case "closed", "unreachable", "partial":
		if at-r.Fresh > int64(interval)*2*60+120 {
			r.Failures = 0
		}
		// At has second precision. A newer lease may finish in that
		// second. Keep its verdict without confirming a failure twice.
		if r.Failures == 0 || at > r.Fresh {
			r.Failures++
		}
		r.Alert = r.Failures >= 2
	default:
		// Unavailable provider data cannot confirm either downtime or recovery.
		r.Failures = 0
		r.Next = r.nextCheck(interval)
		return r
	}
	r.Fresh = at
	r.Last = res.Status
	r.Next = r.nextCheck(interval)
	return r
}
func (s Service) finish(ctx context.Context, j *job, result Result) error {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	p, e := load(ctx, tx, j.Project, j.Kind, true)
	if e != nil || p.Lease != j.Lease {
		return e
	}
	p.Lease = ""
	p.Until = 0
	leaseRevision := p.LeaseRevision
	p.LeaseRevision = ""
	if p.Revision == j.Revision || leaseRevision == j.Revision {
		now := time.Now().UTC()
		at := now.Unix()
		r := p.Readings[j.key()].update(at, p.Policy.Interval, result)
		p.Account = j.Account
		p.AccountAt = j.AccountAt
		p.Reason = ""
		p.BlockedUntil = 0
		switch result.Status {
		case "daily_limit", "account_limit":
			p.BlockedUntil = now.Truncate(24 * time.Hour).Add(24 * time.Hour).Unix()
			r.Next = p.BlockedUntil
		case "key_rejected", "provider_denied", "rate_limit", "operators_unavailable", "quota_unknown", "no_wl", "provider_error", "invalid_reply":
			p.BlockedUntil = at + int64(max(result.Retry, min(p.Policy.Interval*60, 1800)))
		}
		if p.BlockedUntil > at {
			p.Reason = result.Status
		}
		p.Readings[j.key()] = r
		raw, _ := json.Marshal(result)
		_, e = tx.ExecContext(ctx, `INSERT INTO external_probe_results(provider_id,node_id,probe_type,target,status,details_json)
 SELECT $1,id,'axottle_endpoint_v1',$2,$3,$4 FROM nodes WHERE id=$5 AND project_id=$6 AND ip=$7`, p.id(), j.key(), result.Status, raw, j.Node, j.Project, j.Address)
		if e != nil {
			return e
		}
	}
	if e = p.save(ctx, tx); e != nil {
		return e
	}
	return tx.Commit()
}
func (s Service) tick(ctx context.Context, kind string) (bool, error) {
	j, e := s.claim(ctx, kind)
	if e != nil || j == nil {
		return false, e
	}
	run, cancel := context.WithTimeout(ctx, 72*time.Second)
	defer cancel()
	result := s.execute(run, j)
	return true, s.finish(ctx, j, result)
}
