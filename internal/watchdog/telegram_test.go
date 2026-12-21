package watchdog

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2/internal/telegram"
)

func sendReceipt(w *httptest.ResponseRecorder, r *http.Request) {
	w.WriteString(`{"ok":true,"result":{"message_id":21,"chat":{"id":` + r.FormValue("chat_id") + `}}}`)
}

// Use a disposable installation with packaging/watchdog/install.sql and a fake project.
func TestTelegramRotationAndRetries(t *testing.T) {
	url := os.Getenv("TEST_WATCH_TELEGRAM_URL")
	if url == "" {
		t.Skip("requires disposable Watch fixture")
	}
	cfg, e := pgx.ParseConfig(url)
	if e != nil {
		t.Fatal("fixture URL")
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("TRUNCATE axottle_watch.telegram,axottle_watch.telegram_attempts")
	defer exec("RESET ROLE;TRUNCATE axottle_watch.telegram,axottle_watch.telegram_attempts")
	m := Monitor{DB: db, StateFile: filepath.Join(t.TempDir(), "state"), Managed: true, Key: bytes.Repeat([]byte{9}, 32), Chat: "123", Token: "100:legacy"}
	s := State{}
	configure := func(c telegram.Config) {
		t.Helper()
		exec("RESET ROLE")
		tx, e := db.Begin()
		if e != nil || telegram.Save(ctx, tx, m.Key, c) != nil || tx.Commit() != nil {
			t.Fatal("could not save")
		}
		exec("SET ROLE axottle_watch")
		if e = m.configure(ctx, &s); e != nil {
			t.Fatal(e)
		}
	}
	c := telegram.Config{Token: "200:test", Username: "test", Health: true, Recipients: []telegram.Recipient{{Chat: "-100001", Topic: "13"}, {Chat: "-100002"}}}
	configure(c)
	bad := m
	bad.Key = make([]byte, 32)
	if bad.configure(ctx, &s) == nil || bad.conn.Token != "" {
		t.Fatal("accepted wrong key")
	}
	orig := http.DefaultTransport
	defer func() { http.DefaultTransport = orig }()
	calls := map[string]int{}
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/bot200:test/sendMessage" {
			t.Fatal("old token")
		}
		id := r.FormValue("chat_id")
		calls[id]++
		w := httptest.NewRecorder()
		if id == "-100002" && calls[id] == 1 {
			w.WriteHeader(403)
		} else {
			sendReceipt(w, r)
		}
		return w.Result(), nil
	})
	p := &problem{}
	s.Database = p
	now := time.Now()
	changes := []notice{{p: p, text: "hello"}}
	if m.deliver(ctx, &s, now, changes, "") == nil || p.Delivered || !p.notified() {
		t.Fatal("missed partial failure")
	}
	if s.save(m.StateFile) != nil {
		t.Fatal("save")
	}
	s, e = readState(m.StateFile)
	if e != nil {
		t.Fatal(e)
	}
	p = s.Database
	changes[0].p = p
	if e = m.deliver(ctx, &s, now.Add(time.Minute), changes, ""); e != nil || !p.Delivered || calls["-100001"] != 1 || calls["-100002"] != 2 {
		t.Fatal("duplicate or lost retry", e)
	}
	c.Recipients = []telegram.Recipient{{Chat: "-100002"}, {Chat: "-100003"}}
	configure(c)
	changes[0].recovery = true
	if e = m.deliver(ctx, &s, now.Add(2*time.Minute), changes, ""); e != nil || p.notified() || calls["-100001"] != 1 || calls["-100002"] != 3 || calls["-100003"] != 0 {
		t.Fatal("recovery sent to wrong destination")
	}
	configure(telegram.Config{})
	if e = m.deliver(ctx, &s, now, changes, ""); e != nil || len(calls) != 2 {
		t.Fatal("used legacy after disconnect")
	}
}
