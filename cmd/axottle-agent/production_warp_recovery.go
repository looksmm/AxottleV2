package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A healthy wg-quick unit can keep sending UDP after the peer stops replying.
// Only touch the ephemeral socket on an explicitly enabled, managed interface.
const (
	warpStale    = 3 * time.Minute
	warpCooldown = 10 * time.Minute
)

type warpRecoveryStatus struct {
	Enabled     bool       `json:"enabled"`
	LastAttempt *time.Time `json:"last_attempt,omitempty"`
	LastSuccess *time.Time `json:"last_success,omitempty"`
}

type warpRecoveryState struct {
	Agent     string `json:"agent"`
	Interface string `json:"interface"`
	warpRecoveryStatus
}

type warpRecovery struct {
	mu      sync.Mutex
	state   warpRecoveryState
	path    string
	run     func(context.Context, string, ...string) (string, bool)
	managed func(string) bool
	failed  bool
}

func newWarpRecovery(p nativePolicy, dir string) *warpRecovery {
	c := p.WarpControl
	if !p.nodeServices || p.agentID == "" || c == nil || c.Backend == "cloudflare_proxy" {
		return nil
	}
	name := c.Interface
	if c.Backend == "auto" {
		name = "warp"
	}
	if c.validate() != nil {
		return nil
	}
	w := &warpRecovery{
		state: warpRecoveryState{Agent: p.agentID, Interface: name},
		path:  filepath.Join(dir, "warp-recovery.json"), run: nodeStatusCommand, managed: dynamicWarp,
	}
	var saved warpRecoveryState
	if raw, err := privateNativeFile(w.path); err == nil && json.Unmarshal(raw, &saved) == nil && saved.Agent == p.agentID && saved.Interface == name {
		w.state = saved
	}
	return w
}

// A configured local port may be necessary for a firewall rule or another peer.
func dynamicWarp(name string) bool {
	raw, ok := managedWireGuardConfig(name)
	if !ok {
		return false
	}
	for line := range strings.SplitSeq(raw, "\n") {
		key, _, found := strings.Cut(line, "=")
		if found && strings.EqualFold(strings.TrimSpace(key), "ListenPort") {
			return false
		}
	}
	return true
}

func (w *warpRecovery) save(s warpRecoveryState) error {
	if err := persistServiceReceipt(filepath.Dir(w.path), w.path, s); err != nil {
		return errors.New("не удалось сохранить настройку восстановления WARP")
	}
	w.state = s
	return nil
}

func (w *warpRecovery) configure(raw []byte) (warpRecoveryStatus, error) {
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if w == nil || strictTask(raw, &req) != nil || req.Enabled == nil {
		return warpRecoveryStatus{}, errors.New("управление восстановлением WARP недоступно")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.state
	if *req.Enabled && !w.managed(s.Interface) {
		return warpRecoveryStatus{}, errors.New("для восстановления нужен управляемый WireGuard с автоматическим портом")
	}
	s.Enabled = *req.Enabled
	if err := w.save(s); err != nil {
		return warpRecoveryStatus{}, err
	}
	w.failed = false
	return s.warpRecoveryStatus, nil
}

func (w *warpRecovery) report(r *warpReport) {
	if w == nil || r.Backend != "native_wireguard" || !r.Installed {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if r.Interface == w.state.Interface && (w.state.Enabled || w.managed(r.Interface)) {
		status := w.state.warpRecoveryStatus
		r.Recovery = &status
	}
}

func (w *warpRecovery) start(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			w.check(ctx, now.UTC())
		}
	}
}

// Accept exactly one peer, never forward its key. Unknown state is not a
// failure signal. A never-established peer has a handshake timestamp of 0.
func staleWarp(ctx context.Context, env warpEnvironment, name string, now time.Time) bool {
	active, ok := env.run(ctx, "systemctl", "is-active", "--", "wg-quick@"+name+".service")
	if !ok || strings.TrimSpace(active) != "active" {
		return false
	}
	data, ok := env.run(ctx, "wg", "show", name, "latest-handshakes")
	fields := strings.Fields(data)
	if !ok || len(fields) != 2 {
		return false
	}
	ts, err := strconv.ParseInt(fields[1], 10, 64)
	return err == nil && ts >= 0 && now.Sub(time.Unix(ts, 0)) >= warpStale
}

func verifiedWarp(ctx context.Context, env warpEnvironment, name string) bool {
	v, ok := warpTrace(ctx, env, []string{"--noproxy", "*", "--interface", "if!" + name})
	return ok && (v == "on" || v == "plus")
}

func (w *warpRecovery) check(ctx context.Context, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.state
	prior := w.failed
	w.failed = false
	if !s.Enabled || (s.LastAttempt != nil && now.Sub(*s.LastAttempt) < warpCooldown) || !w.managed(s.Interface) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	env := warpEnvironment{run: w.run}
	if !staleWarp(ctx, env, s.Interface, now) || verifiedWarp(ctx, env, s.Interface) || ctx.Err() != nil {
		return
	}
	if !prior {
		w.failed = true
		return
	}
	// A handshake can arrive during the HTTPS check. Respect a manual stop
	// and confirm local eligibility again immediately before the change.
	if !w.managed(s.Interface) || !staleWarp(ctx, env, s.Interface, now) || ctx.Err() != nil {
		return
	}
	s.LastAttempt = &now
	if err := w.save(s); err != nil {
		log.Print("WARP recovery: cannot persist cooldown")
		return
	}
	if _, ok := w.run(ctx, "wg", "set", s.Interface, "listen-port", "0"); !ok {
		log.Print("WARP recovery: UDP socket change failed")
		return
	}
	for i := 0; i < 3 && ctx.Err() == nil; i++ {
		if verifiedWarp(ctx, env, s.Interface) {
			s.LastSuccess = &now
			if err := w.save(s); err != nil {
				log.Print("WARP recovery: cannot persist confirmation")
			}
			log.Print("WARP recovery: tunnel verified after UDP socket refresh")
			return
		}
		if i < 2 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
	log.Print("WARP recovery: tunnel still unverified after UDP socket refresh")
}
