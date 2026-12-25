package watchdog

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestIWTSYDelivery(t *testing.T) {
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	var messages []string
	reject := false
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if reject {
			w.WriteHeader(503)
		} else {
			messages = append(messages, r.FormValue("text"))
			sendReceipt(w, r)
		}
		return w.Result(), nil
	})
	m := Monitor{StateFile: filepath.Join(t.TempDir(), "state"), Token: "123:dummy", Chat: "100"}
	now := time.Now()
	step := func(status string, passed, total int, want string) {
		t.Helper()
		now = now.Add(6 * time.Hour)
		s, err := readState(m.StateFile)
		if err != nil {
			t.Fatal(err)
		}
		if s.Probes == nil {
			s.Probes = map[string]*problem{"test:443": {}}
		}
		before := len(messages)
		change, send := iwtsyNotice(s.Probes["test:443"], "Test · IWTSY · TCP 443", iwtsySample{status, passed, total, time.Now().Unix() + 21600})
		if send {
			err = m.deliver(t.Context(), &s, now, []notice{change}, "")
			if (err != nil) != reject {
				t.Fatalf("unexpected Telegram result: %v", err)
			}
		}
		if err = s.save(m.StateFile); err != nil {
			t.Fatal(err)
		}
		if want == "" && len(messages) != before || want != "" && (len(messages) != before+1 || !strings.Contains(messages[before], want)) {
			t.Fatalf("%s %d/%d: expected %q, got %v", status, passed, total, want, messages[before:])
		}
	}
	step("ok", 90, 100, "")
	step("partial", 6, 30, "90% → 20% (-70 п. п.)")
	if !strings.Contains(messages[0], "через 6 ч") {
		t.Fatal(messages[0])
	}
	step("partial", 20, 100, "")
	step("partial", 24, 100, "")
	step("cached", 0, 30, "")
	step("partial", 27, 100, "")
	step("provider_error", 0, 0, "")
	step("incomplete", 0, 30, "")
	step("partial", 29, 100, "")
	reject = true
	step("partial", 9, 30, "")
	reject = false
	step("partial", 9, 30, "20% → 30% (+10 п. п.)")
	step("partial", 9, 30, "")
	step("partial", 6, 30, "30% → 20% (-10 п. п.)")
	step("partial", 1, 30, "20% → 3%")
	step("unreachable", 0, 30, "3% → 0%")
	step("closed", 0, 25, "")
	step("partial", 1, 30, "0% → 3%")
	step("partial", 79, 100, "3% → 79%")
	step("ok", 80, 100, "Доступ восстановлен")
	step("ok", 100, 100, "")
	step("closed", 0, 30, "Порт закрыт")
	step("ok", 30, 30, "0% → 100%")
}

func TestIWTSYRecipientBaselines(t *testing.T) {
	p := &problem{Reached: map[string]bool{"a": true, "b": true, "legacy": true}, IWTSY: map[string]int{"a": 20, "b": 30}}
	v := iwtsySample{"partial", 9, 30, 0}
	if !strings.Contains(v.message(p, "a", "site"), "20% → 30%") || v.message(p, "b", "site") != "" || v.message(p, "legacy", "site") != "" || p.IWTSY["legacy"] != 30 {
		t.Fatal("wrong recipient baseline")
	}
	if p.IWTSY["a"] != 20 {
		t.Fatal("unconfirmed delivery changed the baseline")
	}
}

// The disposable fixture has the scoped Watch views, role and one fake
// IWTSY target node:443. Never send a message or invoke a real provider.
func TestEndpointNotices(t *testing.T) {
	url := os.Getenv("TEST_WATCH_PROBE_URL")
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
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	messages := []string{}
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		messages = append(messages, r.FormValue("text"))
		w := httptest.NewRecorder()
		sendReceipt(w, r)
		return w.Result(), nil
	})
	m := Monitor{DB: db, StateFile: filepath.Join(t.TempDir(), "state"), Token: "123:dummy", Chat: "100"}
	for _, step := range []struct {
		code           string
		alert          bool
		failures, want int
	}{
		{"partial", true, 1, 0}, {"partial", true, 2, 1}, {"closed", true, 3, 2}, {"closed", true, 4, 2}, {"cached", true, 0, 2}, {"provider_error", true, 0, 2}, {"ok", false, 0, 3}, {"ok", false, 0, 3},
	} {
		_, e = db.Exec(`UPDATE external_probe_providers SET metadata_json=jsonb_set(metadata_json,'{readings,node:443}',
 jsonb_build_object('status',$1::text,'alert',$2::boolean,'failures',$3::int,'fresh',extract(epoch from now())::bigint,
 'ok',CASE $1 WHEN 'partial' THEN 1 WHEN 'ok' THEN 3 ELSE 0 END,'total',3)) WHERE type='iwtsy' AND metadata_json->>'project'='project'`, step.code, step.alert, step.failures)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec("SET ROLE axottle_watch"); e != nil {
			t.Fatal(e)
		}
		s, e := readState(m.StateFile)
		if e != nil {
			t.Fatal(e)
		}
		changes, ready := s.probeNotices(t.Context(), db)
		if !ready {
			t.Fatal("adapter offline")
		}
		if e = m.deliver(t.Context(), &s, time.Now(), changes, ""); e != nil {
			t.Fatal(e)
		}
		if e = s.save(m.StateFile); e != nil {
			t.Fatal(e)
		}
		if len(messages) != step.want {
			t.Fatal(step.code, len(messages))
		}
		if _, e = db.Exec("RESET ROLE"); e != nil {
			t.Fatal(e)
		}
	}
	if !strings.Contains(messages[0], "IWTSY · TCP 443") || !strings.Contains(messages[1], "33% → 0%") || !strings.Contains(messages[2], "восстановлен") {
		t.Fatal("incomplete notices")
	}
}
