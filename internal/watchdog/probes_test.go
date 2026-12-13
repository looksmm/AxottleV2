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
		w.WriteString(`{"ok":true}`)
		return w.Result(), nil
	})
	m := Monitor{DB: db, StateFile: filepath.Join(t.TempDir(), "state"), Token: "123:dummy", Chat: "100"}
	for _, step := range []struct {
		code  string
		alert bool
		want  int
	}{
		{"partial", false, 0}, {"closed", true, 1}, {"closed", true, 1}, {"cached", true, 1}, {"provider_error", true, 1}, {"ok", false, 2}, {"ok", false, 2},
	} {
		_, e = db.Exec(`UPDATE external_probe_providers SET metadata_json=jsonb_set(metadata_json,'{readings,node:443}',
 jsonb_build_object('status',$1::text,'alert',$2::boolean,'fresh',extract(epoch from now())::bigint,'ok',0,'total',3)) WHERE type='iwtsy' AND metadata_json->>'project'='project'`, step.code, step.alert)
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
	if !strings.Contains(messages[0], "IWTSY · TCP 443") || !strings.Contains(messages[1], "восстановлен") {
		t.Fatal("incomplete notices")
	}
}
