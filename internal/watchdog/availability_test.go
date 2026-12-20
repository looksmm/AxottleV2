package watchdog

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2/internal/availability"
	"github.com/looksmm/AxottleV2/internal/healthpolicy"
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
	policy := healthpolicy.Default()
	now := time.Now()
	n := node{ID: "test", Name: "NE-2"}
	step := func(status string, rate int, expected int) {
		t.Helper()
		v := availability.Signal{Status: status, Since: now.Unix(), Percent: rate, Delta: 10, Title: fmt.Sprintf("Xray %d", rate)}
		var snap Snapshot
		if event := s.path(now, n, v, policy, &snap); event != nil {
			if err := m.deliver(t.Context(), &s, now, []notice{*event}, ""); err != nil {
				t.Fatal(err)
			}
		}
		if status == "incident" && !n.Paused && (len(snap.Incidents) != 1 || snap.Health != "degraded" || !strings.Contains(snap.Incidents[0].Title, v.Title)) {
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
	// An open incident recorded by an older Watch already has a receipt.
	policy.RepeatPaths = true
	step("incident", 80, 1)
	policy.RepeatPaths = false
	step("incident", 60, 1)
	step("incident", 80, 1)
	step("unknown", 0, 1)
	step("pending", 0, 1)
	step("incident", 60, 1)
	step("incident", 0, 1)
	step("incident", 100, 1)
	step("ok", 100, 2)
	step("ok", 100, 2)
	// A fresh incident with default settings still alerts and recovers.
	step("incident", 80, 3)
	step("incident", 60, 3)
	step("ok", 100, 4)
	// Repeats are opt-in. The live policy wins over a stale signal delta.
	policy.RepeatPaths = true
	policy.Delta = 20
	step("incident", 20, 5)
	step("incident", 30, 5)
	step("incident", 40, 6)
	step("incident", 20, 7)
	step("ok", 100, 8)
}
