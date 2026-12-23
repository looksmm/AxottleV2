package flowprobe

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/healthstore"
	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2-sdk/healthpolicy"
)

// The timer polls this gate. A skipped tick must never contact Remnawave or
// start Xray. Track the last start separately from the worker heartbeat.
func Scheduled(ctx context.Context, db *sql.DB, vault *secretstore.Service, project, binary string) error {
	return schedule(ctx, db, project, func(p healthpolicy.Policy, s *healthpolicy.Runtime) error {
		return run(ctx, db, vault, project, binary, false, p.TunnelTTL(), s)
	})
}

func schedule(ctx context.Context, db *sql.DB, project string, work func(healthpolicy.Policy, *healthpolicy.Runtime) error) error {
	// Transaction-scoped lock is released even when an interrupted worker's
	// connection returns to the pool. Publish progress on another connection.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("cannot start scheduled probe")
	}
	defer tx.Rollback()
	var locked bool
	if err = tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,781624589708))`, project).Scan(&locked); err != nil {
		return errors.New("cannot lock scheduled probe")
	}
	if !locked {
		return nil
	}
	p, _, err := healthstore.Load(ctx, tx)
	if err != nil {
		return errors.New("health policy unavailable")
	}
	var s healthpolicy.Runtime
	var raw []byte
	key := "health.tunnels." + project
	err = tx.QueryRowContext(ctx, `SELECT value_json FROM system_settings WHERE key=$1`, key).Scan(&raw)
	if !errors.Is(err, sql.ErrNoRows) && (err != nil || json.Unmarshal(raw, &s) != nil) {
		return errors.New("cannot read tunnel clock")
	}
	store := func() error {
		data, _ := json.Marshal(s)
		_, err := db.ExecContext(ctx, `INSERT INTO system_settings(key,value_json,updated_at) VALUES($1,$2,now())
        ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=now()`, key, data)
		if err != nil {
			return errors.New("cannot store tunnel clock")
		}
		return nil
	}
	now := time.Now().UTC()
	if s.Running {
		s.Error = true
		s.Running = false
	}
	if !p.Scheduler || (s.Scheduler && !s.AtTunnel.After(now) && now.Sub(s.AtTunnel) < healthpolicy.Seconds(p.Tunnel)-time.Second) {
		s.Scheduler = p.Scheduler
		return store()
	}
	s = healthpolicy.Runtime{Scheduler: true, AtTunnel: now, Running: true}
	if err = store(); err != nil {
		return err
	}
	err = work(p, &s)
	s.Running = false
	s.Error = err != nil
	return errors.Join(err, store())
}
