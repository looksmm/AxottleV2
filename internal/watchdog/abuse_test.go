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

// The dedicated test URL must point to a disposable database with the
// scoped Watch views installed and one synthetic alert in abuse_alerts.
func TestAbuseDelivery(t *testing.T) {
	url := os.Getenv("TEST_WATCH_ABUSE_URL")
	if url == "" {
		t.Skip("requires disposable Watch fixture")
	}
	cfg, e := pgx.ParseConfig(url)
	if e != nil {
		t.Fatal("fixture URL")
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	calls := 0
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if !strings.Contains(r.FormValue("text"), "Anti-abuse") {
			t.Error("missing alert")
		}
		w := httptest.NewRecorder()
		w.WriteString(`{"ok":true}`)
		return w.Result(), nil
	})
	m := Monitor{DB: db, StateFile: filepath.Join(t.TempDir(), "state"), Token: "123:dummy", Chat: "100"}
	for range 2 {
		s, err := readState(m.StateFile)
		if err != nil {
			t.Fatal(err)
		}
		entries, ready := s.abuseNotices(t.Context(), db)
		if !ready {
			t.Fatal("missing adapter")
		}
		if err = m.deliver(t.Context(), &s, time.Now(), entries, ""); err != nil {
			t.Fatal(err)
		}
		if err = s.save(m.StateFile); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("got %d requests", calls)
	}
}
