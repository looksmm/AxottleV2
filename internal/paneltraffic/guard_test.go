package paneltraffic

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2/internal/hostsecurity"
)

func TestOptInSSHIndependentOfPanel(t *testing.T) {
	dir := t.TempDir()
	c := OpenCenter(New(), filepath.Join(dir, "panel-security"), "", "")
	c.guardPath = filepath.Join(dir, "guard-status.json")
	const site = "https://owner.example"
	patch := func(body string) int {
		r := httptest.NewRequest("PATCH", site+SecurityPath, strings.NewReader(body))
		r.Header.Set("Origin", site)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		c.ServeHTTP(w, r)
		return w.Code
	}
	var actions []string
	control := func(action string) bool { actions = append(actions, action); return true }
	ready := func() bool { return true }
	enable := `{"revision":1,"fail2ban_enabled":true}`
	if syncOptIn(dir, "inactive", control, ready) != "optin_off" || len(actions) != 0 ||
		patch(enable) != 409 || patch(`{"revision":1,"enabled":false,"fail2ban_enabled":true}`) != 400 {
		t.Fatal("unprepared host or ambiguous request")
	}
	if err := writeFile(c.guardPath, guardStatus{At: time.Now().Unix(), State: "optin_off"}); err != nil {
		t.Fatal(err)
	}
	if patch(enable) != 200 || patch(enable) != 409 || c.settings.Paused ||
		syncOptIn(dir, "inactive", control, ready) != "optin_on" {
		t.Fatal("independent opt-in")
	}
	next := Defaults()
	next.Revision = 2
	if c.Update(next) != 200 || patch(`{"revision":3,"enabled":false}`) != 200 ||
		syncOptIn(dir, "active", control, ready) != "optin_on" ||
		syncOptIn(dir, "active", control, func() bool { return false }) != "optin_error" {
		t.Fatal("panel switch or older threshold editor changed SSH preference")
	}
	if patch(`{"revision":4,"fail2ban_enabled":false}`) != 200 || !c.settings.Paused ||
		syncOptIn(dir, "active", control, ready) != "optin_off" ||
		syncOptIn(dir, "inactive", control, ready) != "optin_off" || strings.Join(actions, ",") != "start,stop" {
		t.Fatal("stop or restart", actions)
	}
}

func TestAutomaticProtectionAndPersistedPause(t *testing.T) {
	m, now := fixedClock()
	dir := t.TempDir()
	location := filepath.Join(dir, "panel-security")
	c := OpenCenter(m, location, "123:private", "-100")
	if c.settings.Paused || !c.settings.Telegram || guardPaused(dir) {
		t.Fatal("fresh install")
	}
	const site = "https://owner.example"
	patch := func(data, origin string) int {
		r := httptest.NewRequest("PATCH", site+SecurityPath, strings.NewReader(data))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		c.ServeHTTP(w, r)
		return w.Code
	}
	const pause = `{"revision":1,"enabled":false}`
	if patch(pause, "") != 403 || patch(pause, "https://other.example") != 403 || patch(`{"revision":1}`, site) != 400 || patch(`{"enabled":false,"revision":1,"command":"bad"}`, site) != 400 {
		t.Fatal("invalid update")
	}
	ip := "192.0.2.1:42"
	for range policies[login].burst {
		perform(m, ip, "/api/v1/auth/login", 204)
	}
	if perform(m, ip, "/api/v1/auth/login", 204).Code != 429 {
		t.Fatal("new installation must limit logins")
	}
	if patch(pause, site) != 200 || !m.Snapshot().Paused || !guardPaused(dir) || patch(pause, site) != 409 {
		t.Fatal("pause not stored")
	}
	for range policies[login].totalBurst - policies[login].burst {
		if perform(m, ip, "/api/v1/auth/login", 204).Code != 204 {
			t.Fatal("per-source rate still enforced")
		}
	}
	if perform(m, ip, "/api/v1/auth/login", 204).Code != 429 {
		t.Fatal("lost global cap")
	}
	m2, _ := fixedClock()
	c = OpenCenter(m2, location, "123:private", "-100")
	calls := 0
	c.send = func(context.Context, string) error { calls++; return nil }
	c.record(now.Unix(), &hostsecurity.SSH{Failed: 13}, hostsecurity.Metrics{})
	c.notify(t.Context(), now.Unix())
	if calls != 0 || !m2.Snapshot().Paused || len(c.Overview(1).Events) == 0 {
		t.Fatal("pause must keep history only")
	}
	change := Defaults()
	change.Revision = 2
	change.SSH = 12
	change.Telegram = true
	if c.Update(change) != 200 || !guardPaused(dir) {
		t.Fatal("older UI overrode switch")
	}
	if patch(`{"revision":3,"enabled":true}`, site) != 200 || guardPaused(dir) || c.settings.SSH != 12 || m2.Snapshot().Paused {
		t.Fatal("resume")
	}
	c.notify(t.Context(), now.Unix())
	if calls != 1 {
		t.Fatal("notifications not resumed")
	}
}

func TestOldPolicyAndManagedScope(t *testing.T) {
	dir := t.TempDir()
	data, _ := json.Marshal(Defaults())
	raw := strings.Replace(string(data), `"protection_paused":false,`, "", 1)
	if err := os.WriteFile(filepath.Join(dir, "policy.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	c := OpenCenter(New(), dir, "123:private", "-100")
	if c.settings.Telegram || c.settings.Paused || c.invalidPolicy {
		t.Fatal("overrode existing policy")
	}
	var calls []string
	run := func(args ...string) bool { calls = append(calls, strings.Join(args, " ")); return true }
	if syncGuard(false, true, run) != "external" || strings.Join(calls, "|") != "status sshd" {
		t.Fatal(calls)
	}
	calls = nil
	if syncGuard(true, true, run) != "paused" || syncGuard(true, false, run) != "active" || strings.Join(calls, "|") != "status axottlev2-sshd|set axottlev2-sshd idle on|status axottlev2-sshd|set axottlev2-sshd idle off" {
		t.Fatal(calls)
	}
	if syncGuard(true, false, func(...string) bool { return false }) != "unavailable" {
		t.Fatal("unconfirmed protection")
	}
	path := filepath.Join(dir, "status.json")
	if writeFile(path, guardStatus{At: 1000, State: "active"}) != nil || readGuardStatus(path, 1010) != "active" || readGuardStatus(path, 1091) != "unknown" || readGuardStatus(path, 999) != "unknown" {
		t.Fatal("status freshness")
	}
}
