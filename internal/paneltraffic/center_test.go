package paneltraffic

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2/internal/hostsecurity"
)

func TestPolicyChangesAreValidatedAndPersistent(t *testing.T) {
	m, now := fixedClock()
	dir := t.TempDir()
	c := OpenCenter(m, dir, "", "")
	put := func(body, origin string) int {
		r := httptest.NewRequest("PUT", "https://owner.example"+SecurityPath, strings.NewReader(body))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		c.ServeHTTP(w, r)
		return w.Code
	}
	const site = "https://owner.example"
	next := Defaults()
	next.Login = 2
	next.Limited = 3
	b, _ := json.Marshal(next)
	if put(string(b), "") != 403 || put(string(b), "https://other.example") != 403 || put(string(b)+"{}", site) != 400 || put(string(b)+strings.Repeat(" ", 4096), site) != 400 {
		t.Fatal("origin/body policy")
	}
	bad := next
	bad.API = 0
	if c.Update(bad) != 400 {
		t.Fatal("disabled api limit")
	}
	bad = next
	bad.Telegram = true
	if c.Update(bad) != 400 {
		t.Fatal("no destination")
	}
	const ip = "192.0.2.1:20"
	for range policies[login].burst {
		perform(m, ip, "/api/v1/auth/login", 204)
	}
	if put(string(b), site) != 200 || put(string(b), site) != 409 {
		t.Fatal("concurrent update")
	}
	if perform(m, ip, "/api/v1/auth/login", 204).Code != 429 {
		t.Fatal("settings refilled depleted budget")
	}
	*now = now.Add(time.Second)
	for range 2 {
		if perform(m, ip, "/api/v1/auth/login", 204).Code != 204 {
			t.Fatal("live rate")
		}
	}
	if len(m.Snapshot().Signals) != 0 {
		t.Fatal("limit threshold")
	}
	after := OpenCenter(New(), dir, "", "")
	if after.settings.Revision != 2 || after.monitor.Snapshot().Groups[login].PerSecond != 2 {
		t.Fatal("lost settings on restart")
	}
	if os.WriteFile(filepath.Join(dir, "policy.json"), []byte("{"), 0600) != nil {
		t.Fatal("fixture")
	}
	broken := OpenCenter(New(), dir, "", "")
	if broken.settings != Defaults() || broken.Overview(1).Storage || broken.Update(next) != 503 {
		t.Fatal("corrupt policy")
	}
}

func TestHistoryAndDelivery(t *testing.T) {
	m, now := fixedClock()
	dir := t.TempDir()
	c := OpenCenter(m, dir, "123:private", "-100")
	settings := Defaults()
	settings.Telegram = true
	if c.Update(settings) != 200 {
		t.Fatal("enable")
	}
	var calls int
	c.send = func(_ context.Context, msg string) error {
		calls++
		if !strings.Contains(msg, "SSH") || strings.Contains(msg, "private") || strings.Contains(msg, "192.") {
			t.Fatal("unexpected message")
		}
		if calls == 1 {
			return errors.New("unavailable")
		}
		return nil
	}
	for range 10 {
		perform(m, "192.0.2.1:10", "/api/v1/auth/login", 401)
	}
	record := func(n int) {
		var ssh *hostsecurity.SSH
		if n >= 0 {
			ssh = &hostsecurity.SSH{At: now.Unix(), Failed: n}
		}
		c.record(now.Unix(), ssh, hostsecurity.Metrics{})
		c.notify(t.Context(), now.Unix())
	}
	record(12)
	if v := c.Overview(1); calls != 1 || v.Notification != "failed" || len(v.Events) != 2 || len(v.History) != 1 || v.History[0].Denied != 10 {
		t.Fatal(v)
	}
	*now = now.Add(30 * time.Second)
	record(17)
	if calls != 1 || len(c.store.Events) != 2 {
		t.Fatal("duplicate")
	}
	*now = now.Add(5 * time.Minute)
	record(13)
	if calls != 2 || c.notification != "sent" {
		t.Fatal("retry")
	}
	record(14)
	record(1)
	record(12)
	if calls != 2 {
		t.Fatal("per-kind cooldown")
	}
	c.flush()
	b, e := os.ReadFile(filepath.Join(dir, "history.json"))
	if e != nil || strings.Contains(string(b), "private") || strings.Contains(string(b), "192.") {
		t.Fatal("archive privacy")
	}
	restarted := OpenCenter(New(), dir, "123:private", "-100")
	restarted.send = func(context.Context, string) error { t.Fatal("cooldown lost"); return nil }
	restarted.record(now.Unix(), &hostsecurity.SSH{Failed: 13}, hostsecurity.Metrics{})
	restarted.notify(t.Context(), now.Unix())
	if len(restarted.Overview(1).History) != 1 {
		t.Fatal("lost history")
	}
	*now = now.Add(48 * time.Hour)
	record(0)
	if len(c.Overview(1).History) != 0 || len(c.Overview(7).History) != 1 {
		t.Fatal("time ranges")
	}
	*now = now.Add(31 * 24 * time.Hour)
	record(0)
	if len(c.Overview(30).History) != 0 || len(c.store.Events) != 0 {
		t.Fatal("retention")
	}
}

func TestMissingSSHAndEventBounds(t *testing.T) {
	m, now := fixedClock()
	c := OpenCenter(m, t.TempDir(), "", "")
	tick := func(v *hostsecurity.SSH) {
		*now = now.Add(30 * time.Second)
		c.record(now.Unix(), v, hostsecurity.Metrics{})
	}
	tick(nil)
	if len(c.store.Events) != 0 {
		t.Fatal("unconfigured monitor raised alarm")
	}
	tick(&hostsecurity.SSH{Failed: 50})
	tick(nil)
	tick(nil)
	if len(c.store.Events) != 2 || !c.store.Events[0].Active || !c.store.Events[1].Active {
		t.Fatal("missing summary is not recovery")
	}
	tick(&hostsecurity.SSH{})
	if c.store.Events[0].Active || c.store.Events[1].Active {
		t.Fatal("recovery")
	}
	for range maxEvents + 20 {
		tick(&hostsecurity.SSH{Failed: 10})
		tick(&hostsecurity.SSH{})
	}
	if len(c.store.Events) != maxEvents {
		t.Fatal("event cap")
	}
}

type recoverySource struct {
	claim    func() (string, int, error)
	received string
}

func (s *recoverySource) ClaimRecoveryAlert(context.Context) (string, int, error) { return s.claim() }
func (s *recoverySource) ConfirmRecoveryAlert(_ context.Context, id string) error {
	s.received = id
	return nil
}

func TestRecoveryNoticePolicy(t *testing.T) {
	c := OpenCenter(New(), t.TempDir(), "123:fixture", "-100")
	clock := time.Now().Unix()
	claims := 0
	sent := 0
	source := &recoverySource{claim: func() (string, int, error) { claims++; return "batch", 3, nil }}
	c.Recovery = source
	c.send = func(_ context.Context, text string) error {
		sent++
		if !strings.Contains(text, "Новых случаев — 3") || !strings.Contains(text, "SSH") {
			t.Error("expected combined message", text)
		}
		if sent == 1 {
			return errors.New("unavailable")
		}
		return nil
	}
	tick := func() {
		c.record(clock, &hostsecurity.SSH{At: clock, Failed: 14}, hostsecurity.Metrics{})
		c.notify(t.Context(), clock)
	}
	c.settings.Paused = true
	tick()
	c.settings.Paused = false
	c.settings.Telegram = false
	tick()
	if claims != 0 || sent != 0 {
		t.Fatal("disabled channel reserved a batch")
	}
	c.settings.Telegram = true
	tick()
	clock += 299
	tick()
	if sent != 1 || claims != 1 || source.received != "" || c.Overview(1).Events[0].Delivered {
		t.Fatal("retry before cooldown or false receipt")
	}
	clock++
	tick()
	if sent != 2 || claims != 2 || source.received != "batch" || !c.Overview(1).Events[0].Delivered {
		t.Fatal("lost batch after retry")
	}
}

func TestRecoveryNoticeRevocationAndOutage(t *testing.T) {
	c := OpenCenter(New(), t.TempDir(), "123:fixture", "-100")
	now := time.Now().Unix()
	sent := 0
	c.send = func(_ context.Context, text string) error {
		sent++
		if !strings.Contains(text, "SSH") || strings.Contains(text, "восстановление") {
			t.Error("expected only host events")
		}
		return nil
	}
	c.record(now, &hostsecurity.SSH{At: now, Failed: 14}, hostsecurity.Metrics{})
	source := &recoverySource{claim: func() (string, int, error) {
		next := c.Overview(1).Settings
		next.Telegram = false
		if c.Update(next) != 200 {
			t.Fatal("could not disable channel")
		}
		return "late", 1, nil
	}}
	c.Recovery = source
	c.notify(t.Context(), now)
	if sent != 0 || source.received != "" {
		t.Fatal("sent despite revocation")
	}
	next := c.Overview(1).Settings
	next.Telegram = true
	if c.Update(next) != 200 {
		t.Fatal("could not enable channel")
	}
	source.claim = func() (string, int, error) { return "", 0, errors.New("database unavailable") }
	c.notify(t.Context(), now)
	if sent != 1 || source.received != "" {
		t.Fatal("unavailable database suppressed host event")
	}
}
