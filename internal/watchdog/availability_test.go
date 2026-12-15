package watchdog

import (
	"github.com/looksmm/axottle/internal/availability"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestOneNotificationPerNode(t *testing.T) {
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	count := 0
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		count++
		w := httptest.NewRecorder()
		w.WriteString(`{"ok":true}`)
		return w.Result(), nil
	})
	s := State{}
	m := Monitor{StateFile: filepath.Join(t.TempDir(), "state"), Token: "100:test", Chat: "-100002"}
	now := time.Now()
	n := node{ID: "test", Name: "RU-6"}
	step := func(status string, rate int, expected int) {
		t.Helper()
		v := availability.Signal{Status: status, Since: now.Unix(), Percent: rate, Delta: 10, Title: "Xray"}
		var snap Snapshot
		if event := s.path(now, n, v, &snap); event != nil {
			if err := m.deliver(t.Context(), &s, now, []notice{*event}, ""); err != nil {
				t.Fatal(err)
			}
		}
		if status == "incident" && !n.Paused && (len(snap.Incidents) != 1 || snap.Health != "degraded") {
			t.Fatal(snap)
		}
		if count != expected {
			t.Fatal(status, count, expected)
		}
		if e := s.save(m.StateFile); e != nil {
			t.Fatal(e)
		}
		var e error
		s, e = readState(m.StateFile)
		if e != nil {
			t.Fatal(e)
		}
	}
	n.Muted = true
	step("incident", 20, 0)
	n.Muted = false
	step("incident", 20, 1)
	step("incident", 20, 1)
	step("incident", 29, 1)
	step("incident", 30, 2)
	step("incident", 20, 3)
	step("unknown", 0, 3)
	step("ok", 100, 4)
	step("ok", 100, 4)
}
