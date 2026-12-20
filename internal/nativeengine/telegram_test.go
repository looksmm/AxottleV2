package nativeengine

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	tg "github.com/looksmm/AxottleV2/internal/telegram"
)

// Run on an isolated project with install.sql applied. Only the encrypted
// connection and the Watch status cross the test schema boundary.
func TestTelegramTransaction(t *testing.T) {
	url := os.Getenv("TEST_TELEGRAM_API_URL")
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
	exec("TRUNCATE axottle_watch.telegram,axottle_watch.telegram_attempts")
	defer exec("TRUNCATE axottle_watch.telegram,axottle_watch.telegram_attempts")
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
		state, view, e := plane.telegramView(ctx, "project", key, admin)
		if e != nil || !state.health.Has("panel") || state.health.Scheduler || state.health.Days != 11 || state.abuse.Policy.Enabled || state.lab || state.iw || state.routes != routes {
			t.Fatal("routing changed a scheduler", e)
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
