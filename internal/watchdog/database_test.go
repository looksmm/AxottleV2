package watchdog

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Simulate Watch restarts and a failed recovery without talking to Telegram.
func TestDatabaseOutageTransitions(t *testing.T) {
	orig := http.DefaultTransport
	defer func() { http.DefaultTransport = orig }()
	var calls []string
	failNext := false
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.FormValue("text"))
		w := httptest.NewRecorder()
		if failNext {
			w.WriteHeader(503)
		} else {
			w.WriteString(`{"ok":true}`)
		}
		return w.Result(), nil
	})
	m := Monitor{StateFile: filepath.Join(t.TempDir(), "state"), Token: "100:test", Chat: "-100002"}
	now := time.Unix(1700000000, 0).UTC()
	step := func(ok bool, expected int) {
		t.Helper()
		s, err := readState(m.StateFile)
		if err != nil {
			t.Fatal(err)
		}
		event := s.databaseNotice(now, ok)
		if event != nil {
			if err = s.save(m.StateFile); err != nil {
				t.Fatal(err)
			}
			err = m.deliver(t.Context(), &s, now, []notice{*event}, "")
			if (err != nil) != failNext {
				t.Fatal("unexpected delivery", err)
			}
			failNext = false
		}
		if err = s.save(m.StateFile); err != nil {
			t.Fatal(err)
		}
		if len(calls) != expected {
			t.Fatalf("at %v expected %d sends, got %v", now, expected, calls)
		}
		now = now.Add(30 * time.Second)
	}
	// A brief outage and a single healthy tick start a fresh grace period.
	step(false, 0)
	step(false, 0)
	step(true, 0)
	for range 4 {
		step(false, 0)
	}
	step(false, 1)
	for _, ok := range []bool{false, true, true, false, true, false, true, true} {
		step(ok, 1)
	}
	step(true, 2)
	s, err := readState(m.StateFile)
	if err != nil || s.Database != nil || s.DatabaseGood != 0 {
		t.Fatal("incident survived its recovery", err)
	}
	// A failure on the very next tick must wait the full two minutes.
	for range 4 {
		step(false, 2)
	}
	step(false, 3)
	step(true, 3)
	step(true, 3)
	failNext = true
	step(true, 4)
	step(true, 5)
	step(true, 5)
	for i, rec := range []bool{false, true, false, true, true} {
		if strings.Contains(calls[i], "восстановлен") != rec {
			t.Fatal(calls)
		}
	}
}

func TestDatabasePartialDelivery(t *testing.T) {
	now := time.Now()
	p := &problem{Incident: Incident{Since: now.Add(-4 * time.Minute)}, Reached: map[string]bool{"a": true}}
	s := State{Database: p}
	if n := s.databaseNotice(now, false); n == nil || n.recovery || n.p != p {
		t.Fatal("missing recipient must be retried")
	}
	p.Delivered = true
	if n := s.databaseNotice(now, false); n != nil {
		t.Fatal("repeat alarm")
	}
}
