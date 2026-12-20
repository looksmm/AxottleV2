package flowprobe

import (
	"context"
	"database/sql"
	"errors"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2/internal/healthpolicy"
	"os"
	"testing"
	"time"
)

func TestScheduleDB(t *testing.T) {
	dsn := os.Getenv("TEST_SCHEDULE_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE system_settings(key text PRIMARY KEY,value_json jsonb,updated_at timestamptz default now())`)
	defer exec("DROP TABLE system_settings")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	n := 0
	work := func(p healthpolicy.Policy, s *healthpolicy.Runtime) error {
		n++
		s.Count = 2
		s.OK = 2
		return schedule(ctx, db, "a", func(healthpolicy.Policy, *healthpolicy.Runtime) error { return errors.New("overlap") })
	}
	run := func(want int) {
		t.Helper()
		if err := schedule(ctx, db, "a", work); err != nil || n != want {
			t.Fatal(n, want, err)
		}
	}
	run(1)
	run(1)
	exec(`INSERT INTO system_settings(key,value_json) VALUES('health.settings','{"scheduler_enabled":false}')`)
	run(1)
	exec(`UPDATE system_settings SET value_json='{"scheduler_enabled":true,"unit_synthetic_interval":3600}' WHERE key='health.settings'`)
	run(2)
	exec(`UPDATE system_settings SET value_json=jsonb_set(value_json,'{at_tunnel}',to_jsonb(now()-interval '31 minutes')) WHERE key='health.tunnels.a'`)
	run(2)
	exec(`UPDATE system_settings SET value_json='{"unit_synthetic_interval":1800}' WHERE key='health.settings'`)
	run(3)
	exec(`UPDATE system_settings SET value_json='{"unit_synthetic_interval":0}' WHERE key='health.settings'`)
	if err := schedule(ctx, db, "a", work); err == nil || n != 3 {
		t.Fatal("invalid schedule started a probe")
	}
}
