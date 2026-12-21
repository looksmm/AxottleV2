package paneltraffic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2/internal/hostsecurity"
	"github.com/looksmm/AxottleV2/internal/telegram"
)

const SecurityPath = "/api/v1/panel/security"
const hours = 30 * 24
const maxEvents = 128

type Settings struct {
	Revision int64 `json:"revision"`
	// Older policies omit this field. Their existing limits stay active.
	Paused   bool  `json:"protection_paused"`
	Fail2Ban bool  `json:"fail2ban_enabled"`
	Login    int   `json:"login_rps"`
	API      int   `json:"api_rps"`
	Web      int   `json:"web_rps"`
	SSH      int   `json:"ssh_threshold"`
	Logins   int64 `json:"login_threshold"`
	Limited  int64 `json:"limited_threshold"`
	Denied   int64 `json:"denied_threshold"`
	Telegram bool  `json:"telegram"`
}

func Defaults() Settings {
	return Settings{Revision: 1, Login: policies[login].perSecond, API: policies[api].perSecond, Web: policies[web].perSecond, SSH: 10, Logins: 10, Limited: 1, Denied: 20}
}

func (s Settings) valid() bool {
	return s.Revision > 0 && s.Revision < 1<<53 &&
		s.Login >= 1 && s.Login <= 5 && s.API >= 5 && s.API <= 120 &&
		s.Web >= 10 && s.Web <= 200 && s.SSH >= 3 && s.SSH <= 1000 &&
		s.Logins >= 3 && s.Logins <= 1000 && s.Limited >= 1 && s.Limited <= 10000 &&
		s.Denied >= 5 && s.Denied <= 1000
}

// Per-source refill rates can change live. The global budgets, bursts and
// concurrent ceilings are independent and cannot be disabled from the panel.
func (s Settings) limit(g group) policy {
	p := policies[g]
	switch g {
	case login:
		p.perSecond = s.Login
	case api:
		p.perSecond = s.API
	case web:
		p.perSecond = s.Web
	}
	return p
}

type event struct {
	Kind      string `json:"kind"`
	Start     int64  `json:"start"`
	Last      int64  `json:"last"`
	Peak      int64  `json:"peak"`
	Active    bool   `json:"active"`
	Delivered bool   `json:"delivered"`
}

type archive struct {
	History  map[int64]period `json:"history"`
	Events   []event          `json:"events"`
	LastSent map[string]int64 `json:"last_sent"`
}

func (a *archive) valid() bool {
	if len(a.Events) > maxEvents || len(a.History) > hours {
		return false
	}
	for k := range a.LastSent {
		if _, ok := titles[k]; !ok {
			return false
		}
	}
	for _, e := range a.Events {
		if _, ok := titles[e.Kind]; !ok || e.Start <= 0 || e.Last < e.Start || e.Peak < 1 {
			return false
		}
	}
	return true
}

// RecoveryAlerts returns a reservation and a count, never node identifiers
// or raw diagnostic text. The sampling worker is its only caller.
type RecoveryAlerts interface {
	ClaimRecoveryAlert(context.Context) (string, int, error)
	ConfirmRecoveryAlert(context.Context, string) error
}

type Center struct {
	Recovery                      RecoveryAlerts
	mu                            sync.Mutex
	monitor                       *Monitor
	dir                           string
	guardPath                     string
	backupPath                    string
	store                         archive
	settings                      Settings
	storageOK                     bool
	invalidPolicy, invalidHistory bool
	sample                        hostsecurity.Sampler
	metrics                       hostsecurity.Metrics
	ssh                           *hostsecurity.SSH
	at                            int64
	notification                  string
	send                          func(context.Context, string) error
	retryAt                       int64
	recoveryReadFailed            bool
	dirty                         bool
}

func loadFile(path string, into any) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	dec := json.NewDecoder(io.LimitReader(f, 1<<20))
	dec.DisallowUnknownFields()
	if e = dec.Decode(into); e != nil {
		return e
	}
	if dec.Decode(&struct{}{}) != io.EOF {
		return errors.New("invalid data")
	}
	return nil
}

func writeFile(path string, data any) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".security-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(data)
	if e == nil {
		e = f.Sync()
	}
	if err := f.Close(); e == nil {
		e = err
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}

func OpenCenter(m *Monitor, dir, token, chat string) *Center {
	c := &Center{monitor: m, dir: dir, guardPath: guardStatusFile, backupPath: backupStatusFile, settings: Defaults(), notification: "unconfigured"}
	r := telegram.Recipient{Chat: chat}
	if token != "" && r.Valid() {
		c.notification = "ready"
		c.send = func(ctx context.Context, text string) error { return telegram.Send(ctx, token, r, text) }
	}
	c.storageOK = os.MkdirAll(dir, 0700) == nil
	var settings Settings
	if e := loadFile(filepath.Join(dir, "policy.json"), &settings); e == nil && settings.valid() {
		c.settings = settings
	} else if errors.Is(e, os.ErrNotExist) {
		c.settings.Telegram = c.send != nil
	} else {
		c.invalidPolicy = true
	}
	if e := loadFile(filepath.Join(dir, "history.json"), &c.store); (e != nil && !errors.Is(e, os.ErrNotExist)) || !c.store.valid() {
		c.store = archive{}
		c.invalidHistory = true
	}
	if c.store.History == nil {
		c.store.History = make(map[int64]period)
	}
	if c.store.LastSent == nil {
		c.store.LastSent = make(map[string]int64)
	}
	for i := range c.store.Events {
		c.dirty = c.dirty || c.store.Events[i].Active
		c.store.Events[i].Active = false
	}
	if !c.storageOK || c.invalidPolicy || c.invalidHistory {
		log.Print("panel_security storage unavailable or invalid, check security data directory")
	}
	m.mu.Lock()
	m.settings = c.settings
	m.mu.Unlock()
	return c
}

func (c *Center) Update(next Settings) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	// A threshold editor from a prior release cannot change the switch.
	next.Paused = c.settings.Paused
	next.Fail2Ban = c.settings.Fail2Ban
	if !next.valid() || next.Telegram && c.send == nil {
		return http.StatusBadRequest
	}
	return c.save(next)
}

func (c *Center) setProtection(revision int64, enabled, fail2ban *bool) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.settings
	next.Revision = revision
	if fail2ban != nil {
		if *fail2ban && readGuardStatus(c.guardPath, time.Now().Unix()) != "optin_off" {
			return http.StatusConflict
		}
		next.Fail2Ban = *fail2ban
	} else {
		next.Paused = !*enabled
	}
	return c.save(next)
}

func (c *Center) save(next Settings) int {
	if next.Revision != c.settings.Revision {
		return http.StatusConflict
	}
	next.Revision++
	if c.invalidPolicy || writeFile(filepath.Join(c.dir, "policy.json"), next) != nil {
		c.storageOK = false
		return http.StatusServiceUnavailable
	}
	c.settings = next
	c.monitor.mu.Lock()
	c.monitor.settings = next
	c.monitor.mu.Unlock()
	log.Printf("panel_security policy updated revision=%d protection=%t fail2ban_opt_in=%t login_rps=%d api_rps=%d web_rps=%d telegram=%t", next.Revision, !next.Paused, next.Fail2Ban, next.Login, next.API, next.Web, next.Telegram)
	return http.StatusOK
}

type Overview struct {
	Backup       backupStatus         `json:"backup"`
	SSHGuard     string               `json:"ssh_guard"`
	At           int64                `json:"at"`
	SSH          *hostsecurity.SSH    `json:"ssh"`
	Metrics      hostsecurity.Metrics `json:"metrics"`
	Settings     Settings             `json:"settings"`
	Storage      bool                 `json:"storage_ok"`
	Notification string               `json:"notification"`
	Events       []event              `json:"events"`
	History      []period             `json:"history"`
}

func (c *Center) Overview(days int) Overview {
	now := time.Now().Unix()
	guard := readGuardStatus(c.guardPath, now)
	backup := readBackupStatus(c.backupPath, now)
	c.mu.Lock()
	defer c.mu.Unlock()
	v := Overview{At: c.at, SSH: c.ssh, Metrics: c.metrics, Settings: c.settings, Storage: c.storageOK && !c.invalidPolicy && !c.invalidHistory, Notification: c.notification, Events: []event{}}
	v.SSHGuard = guard
	v.Backup = backup
	if days != 7 && days != 30 {
		days = 1
	}
	// Include the current UTC hour. Empty slots are distinct from a measured zero.
	first := c.at - c.at%3600 - int64(days*24-1)*3600
	for i := len(c.store.Events) - 1; i >= 0; i-- {
		e := c.store.Events[i]
		if e.Last >= first {
			v.Events = append(v.Events, e)
		}
	}
	v.History = make([]period, 0, days*24)
	for at := first; at > 0 && at <= c.at; at += 3600 {
		p := c.store.History[at]
		if p.At == at {
			v.History = append(v.History, p)
		}
	}
	return v
}

func (m *Monitor) sample(now int64) ([2]period, Counters, Counters) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.pending
	m.pending = [2]period{}
	all, byGroup, _ := m.lastMinute(now)
	return p, all, byGroup[login].Counters
}

var titles = map[string]string{
	"ssh":      "Отказы SSH за 5 минут",
	"login":    "Отказы при входе в панель за минуту",
	"limited":  "Ответы HTTP 429 за минуту",
	"denied":   "Ответы HTTP 401/403 за минуту",
	"errors":   "Ошибки HTTP 5xx за минуту",
	"ssh_lost": "Нет свежей сводки SSH",
	"disk":     "Заполнено диска, %",
}

// Only aggregate numbers cross the boundary to disk or the notifier. Unknown
// SSH state is not a successful check and does not clear an open SSH incident.
func (c *Center) record(now int64, ssh *hostsecurity.SSH, metrics hostsecurity.Metrics) {
	pending, all, auth := c.monitor.sample(now)
	cutoff := now - now%3600 - (hours-1)*3600
	for _, p := range pending {
		if p.At >= cutoff && p.At > 0 {
			v := c.store.History[p.At]
			v.record(p.At, p.Counters)
			c.store.History[p.At] = v
			c.dirty = true
		}
	}
	for i, p := range c.store.History {
		if p.At < cutoff || p.At > now || p.At != i || p.At%3600 != 0 {
			delete(c.store.History, i)
			c.dirty = true
		}
	}
	before := len(c.store.Events)
	c.store.Events = slices.DeleteFunc(c.store.Events, func(e event) bool { return e.Last < cutoff || e.Last > now })
	c.dirty = c.dirty || before != len(c.store.Events)
	checks := map[string]int64{}
	if ssh != nil && ssh.Failed >= c.settings.SSH {
		checks["ssh"] = int64(ssh.Failed)
	}
	if ssh == nil && c.ssh != nil {
		checks["ssh_lost"] = 1
	}
	if auth.Denied >= c.settings.Logins {
		checks["login"] = auth.Denied
	}
	if all.Limited >= c.settings.Limited {
		checks["limited"] = all.Limited
	}
	if all.Denied >= c.settings.Denied && all.Denied*5 >= all.Requests {
		checks["denied"] = all.Denied
	}
	if all.Errors >= 5 && all.Errors*10 >= all.Requests {
		checks["errors"] = all.Errors
	}
	if metrics.Disk != nil && *metrics.Disk >= 90 {
		checks["disk"] = int64(*metrics.Disk)
	}
	for i := range c.store.Events {
		e := &c.store.Events[i]
		if !e.Active {
			continue
		}
		if e.Kind == "ssh_lost" && ssh == nil {
			checks["ssh_lost"] = 1
		}
		if e.Kind == "ssh" && ssh == nil {
			continue
		}
		c.dirty = true
		if n, ok := checks[e.Kind]; ok {
			e.Last = now
			e.Peak = max(e.Peak, n)
			delete(checks, e.Kind)
		} else {
			e.Active = false
		}
	}
	for kind, n := range checks {
		c.dirty = true
		c.store.Events = append(c.store.Events, event{Kind: kind, Start: now, Last: now, Peak: n, Active: true})
	}
	for len(c.store.Events) > maxEvents {
		i := slices.IndexFunc(c.store.Events, func(e event) bool { return !e.Active })
		if i < 0 {
			i = 0
		}
		c.store.Events = slices.Delete(c.store.Events, i, i+1)
	}
	c.at, c.ssh, c.metrics = now, ssh, metrics
}

func (c *Center) notify(ctx context.Context, now int64) {
	c.mu.Lock()
	if c.settings.Paused || !c.settings.Telegram || c.send == nil || now < c.retryAt {
		c.mu.Unlock()
		return
	}
	revision := c.settings.Revision
	c.mu.Unlock()

	var batch string
	var pending int
	if c.Recovery != nil {
		read, cancel := context.WithTimeout(ctx, 2*time.Second)
		var err error
		batch, pending, err = c.Recovery.ClaimRecoveryAlert(read)
		cancel()
		if err != nil {
			// A temporary database failure must not suppress host alerts.
			if !c.recoveryReadFailed && ctx.Err() == nil {
				log.Print("panel_security could not read recovery alerts, retrying on next sample")
			}
			batch, pending = "", 0
		}
		c.recoveryReadFailed = err != nil
	}
	c.mu.Lock()
	if c.settings.Revision != revision || ctx.Err() != nil {
		c.mu.Unlock()
		return
	}
	var selected []int
	text := "AxottleV2 · Требуется проверка"
	for i, e := range c.store.Events {
		if title, ok := titles[e.Kind]; ok && e.Active && !e.Delivered && e.Last == now && now-c.store.LastSent[e.Kind] >= 900 {
			selected = append(selected, i)
			text += fmt.Sprintf("\n%s · %d", title, e.Peak)
		}
	}
	c.mu.Unlock()
	if batch != "" && pending > 0 {
		text += fmt.Sprintf("\nАвтовосстановление защиты приостановлено. Новых случаев — %d. Проверьте раздел «Безопасность → Ноды».", pending)
	} else if len(selected) == 0 {
		return
	}
	// Only the single sampling worker changes events. Never hold the history
	// or traffic lock across a call to Telegram.
	err := c.send(ctx, text)
	if err == nil && batch != "" {
		// Finish the receipt on shutdown, with the same bounded database wait.
		ack, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		if c.Recovery.ConfirmRecoveryAlert(ack, batch) != nil {
			log.Print("panel_security could not persist recovery notification receipt")
		}
		cancel()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.notification = "failed"
		c.retryAt = now + 300
		return
	}
	c.notification = "sent"
	c.dirty = true
	for _, i := range selected {
		c.store.Events[i].Delivered = true
		c.store.LastSent[c.store.Events[i].Kind] = now
	}
}

func (c *Center) flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.invalidHistory || !c.dirty {
		return
	}
	if err := writeFile(filepath.Join(c.dir, "history.json"), &c.store); err != nil {
		if c.storageOK {
			log.Print("panel_security history write failed")
		}
		c.storageOK = false
	} else {
		c.storageOK = true
		c.dirty = false
	}
}

func (c *Center) Run(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		now := time.Now()
		ssh := hostsecurity.ReadSSH(hostsecurity.SummaryPath, now.Unix())
		metrics := c.sample.Sample(now, c.dir)
		c.mu.Lock()
		c.record(now.Unix(), ssh, metrics)
		c.mu.Unlock()
		c.notify(ctx, now.Unix())
		c.flush()
		select {
		case <-ctx.Done():
			c.mu.Lock()
			c.record(time.Now().Unix(), c.ssh, c.metrics)
			c.mu.Unlock()
			c.flush()
			return
		case <-ticker.C:
		}
	}
}
