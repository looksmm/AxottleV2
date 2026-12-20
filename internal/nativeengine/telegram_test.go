package nativeengine

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	tg "github.com/looksmm/AxottleV2/internal/telegram"
)

// The integration runner supplies a dedicated, freshly migrated database.
// A standalone run can instead use a disposable Watch installation.
func TestTelegramTransaction(t *testing.T) {
	url := os.Getenv("TEST_WATCH_FIXTURE_URL")
	fixture := url != ""
	if !fixture {
		url = os.Getenv("TEST_TELEGRAM_API_URL")
	}
	if url == "" {
		t.Skip("requires disposable Watch installation")
	}
	cfg, e := pgx.ParseConfig(url)
	if e != nil {
		t.Fatal("fixture URL")
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(q string) {
		t.Helper()
		if _, e := db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	if fixture {
		if !strings.HasPrefix(cfg.Database, "axottle_watch_test_") {
			t.Fatal("expected a disposable Watch database")
		}
		exec("CREATE SCHEMA axottle_watch")
		defer exec("DROP SCHEMA axottle_watch CASCADE")
		// Exercise the shipped DDL without granting privileges to a real
		// Watch login or installing its background workers.
		for _, name := range []string{"policy", "telegram"} {
			raw, err := os.ReadFile("../../packaging/watchdog/" + name + ".sql")
			if err != nil {
				t.Fatal(err)
			}
			const create = "CREATE TABLE IF NOT EXISTS axottle_watch."
			_, table, found := strings.Cut(string(raw), create)
			body, _, end := strings.Cut(table, "GRANT ")
			if !found || !end {
				t.Fatalf("no Watch table definitions in %s.sql", name)
			}
			exec(create + body)
		}
	} else {
		exec("TRUNCATE axottle_watch.telegram,axottle_watch.telegram_attempts")
		defer exec("TRUNCATE axottle_watch.telegram,axottle_watch.telegram_attempts")
	}
	for _, table := range strings.Fields("external_probe_providers system_settings abuse_policy audit_log") {
		exec("CREATE TEMP TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(`INSERT INTO system_settings(key,value_json) VALUES('health.settings','{"scheduler_enabled":false,"metrics_retention_days":11,"legacy":1,"notification_channels":["panel"]}')`)
	plane := NewAPIPlane(db, nil)
	ctx := t.Context()
	key := bytes.Repeat([]byte{27}, 32)
	before, _, e := plane.telegramView(ctx, "project", key, true)
	if e != nil {
		t.Fatal(e)
	}
	config := tg.Config{Token: "123:secret_value", Username: "test", Recipients: []tg.Recipient{{Chat: "-100010001"}}}
	routes := telegramRoutes{Enabled: true, Health: false, Abuse: true, Lab: false, IW: true}
	save := func(k []byte) error {
		return writeTelegram(ctx, db, "project", "fixture", before.revision, k, config, routes)
	}
	if save(nil) == nil {
		t.Fatal("accepted missing key")
	}
	current, _, e := plane.telegramView(ctx, "project", key, true)
	if e != nil || current.revision != before.revision {
		t.Fatal("partial transaction", e)
	}
	if e = save(key); e != nil {
		t.Fatal(e)
	}
	if !errors.Is(save(key), telegramConflict) {
		t.Fatal("stale revision accepted")
	}
	for _, admin := range []bool{false, true} {
		start := time.Now()
		state, view, e := plane.telegramView(ctx, "project", key, admin)
		if e != nil || !state.health.Has("panel") || state.health.Scheduler || state.health.Days != 11 || state.abuse.Policy.Enabled || state.lab || state.iw || state.routes != routes {
			t.Fatal("routing changed a scheduler", e)
		}
		now, ok := view["now"].(time.Time)
		if !ok || now.Before(start) || now.After(time.Now()) {
			t.Fatal("missing server clock for Watch status")
		}
		watch := view["watch"].(map[string]any)
		age := now.Sub(watch["at"].(time.Time))
		if watch["fresh"] != (age > -time.Minute && age < 2*time.Minute) {
			t.Fatal("Watch freshness and response clock disagree")
		}
		raw, _ := json.Marshal(view)
		if bytes.Contains(raw, []byte(config.Token)) || bytes.Contains(raw, []byte(config.Recipients[0].Chat)) != admin {
			t.Fatal("credential disclosure")
		}
	}
	var safe bool
	e = db.QueryRow(`SELECT value_json->>'legacy'='1' AND NOT EXISTS(SELECT FROM audit_log WHERE metadata_json::text LIKE '%secret_value%' OR metadata_json::text LIKE '%100010001%') FROM system_settings WHERE key='health.settings'`).Scan(&safe)
	if e != nil || !safe {
		t.Fatal("settings loss or audit leak", e)
	}
}
