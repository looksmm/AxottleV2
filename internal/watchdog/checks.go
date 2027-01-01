// Package watchdog checks assigned workloads independently of agent liveness.
package watchdog

import (
	"encoding/json"
	"fmt"
	"github.com/looksmm/AxottleV2-sdk/tcprelay"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	heartbeatTTL  = 2 * time.Minute
	serviceTTL    = 6 * time.Minute
	probeInterval = 5 * time.Minute
	resultTTL     = 2*probeInterval + time.Minute
)

type service struct {
	State string
	At    time.Time
}
type inbound struct {
	Port, Listen, Network string
	Relay                 *tcprelay.Config
}
type installation struct {
	Backend, Interface, Port, Psiphon string
	PsiphonPort                       string `json:"psiphon_port"`
}
type overdue struct {
	Kind, Status string
	Since        time.Time
}
type node struct {
	Origin                               *originCheck
	ID, Name, AgentID                    string
	Heartbeat                            time.Time
	Online, Collect, Paused, Muted, Busy bool
	Mutes, Required                      []string
	Services                             map[string]service
	Inbounds                             []inbound
	Warp                                 installation
	WarpAction                           string
	Overdue                              []overdue
}
type target struct {
	Port     uint16 `json:"port"`
	Protocol string `json:"protocol"`
}
type probe struct {
	Origin        bool
	RelayBackend  tcprelay.Backend
	RelaySite     bool
	Kind          string
	Payload       any
	Binds         map[target][]string
	Warp, Psiphon bool
}
type job struct {
	ID, Status        string
	Created, Finished time.Time
	Result            json.RawMessage
}
type check struct {
	Key, Title, Sample string
	Failed             bool
}

func (n node) live(now time.Time) bool {
	return n.AgentID != "" && n.Online && !n.Heartbeat.IsZero() && now.Sub(n.Heartbeat) < heartbeatTTL
}

func (n node) plan(now time.Time) ([]check, []probe) {
	if n.Paused {
		return nil, nil
	}
	checks := []check{{"agent_offline", "Нет связи с агентом", now.String(), !n.live(now)}}
	if !n.live(now) {
		return checks, nil
	}
	queue := "Есть задачи без результата"
	if len(n.Overdue) > 0 {
		t := n.Overdue[len(n.Overdue)-1]
		queue = fmt.Sprintf("Задач без результата %d · %s (%s, с %s UTC)", len(n.Overdue), short(t.Kind), short(t.Status), t.Since.UTC().Format("02.01 15:04"))
	}
	checks = append(checks, check{"queue", queue, now.String(), len(n.Overdue) > 0})
	required := map[string]bool{"axottle-agent.service": true}
	for _, name := range n.Required {
		required[name] = true
	}
	if slices.ContainsFunc(n.Inbounds, func(i inbound) bool { return i.Network != "tcp_relay" }) && !required["docker:remnanode"] {
		if s := n.Services["remnanode.service"]; s.State != "" && s.State != "absent" && n.Services["docker:remnanode"].State != "active" {
			required["remnanode.service"] = true
		} else {
			required["docker:remnanode"] = true
		}
	}
	if required["docker:remnanode"] {
		required["docker.service"] = true
	}
	// A later installation can switch the backend. A deliberate disconnect
	// disables the tunnel check without disabling Psiphon.
	wg, cli, psi := required["wg-quick@warp.service"], required["warp-svc.service"], required["axottle-psiphon.service"]
	if n.Warp.Backend != "" {
		wg, cli = n.Warp.Backend == "native_wireguard", n.Warp.Backend == "cloudflare_proxy"
		psi = n.Warp.Psiphon == "true"
	}
	if n.WarpAction == "warp.disconnect" {
		wg, cli = false, false
	}
	required["wg-quick@warp.service"] = wg && (n.Warp.Interface == "" || n.Warp.Interface == "warp")
	required["warp-svc.service"] = cli
	required["axottle-psiphon.service"] = psi
	if n.Collect {
		var stale, down []string
		var failedAt time.Time
		for name, expected := range required {
			if !expected {
				continue
			}
			s := n.Services[name]
			if now.Sub(s.At) > serviceTTL {
				stale = append(stale, name)
				continue
			}

			if s.State != "active" {
				down = append(down, name)
				if s.At.After(failedAt) {
					failedAt = s.At
				}
			}
		}
		slices.Sort(stale)
		slices.Sort(down)
		checks = append(checks, check{"telemetry", "Нет свежего отчёта служб · " + strings.Join(stale, ", "), now.String(), len(stale) > 0})
		if len(stale) == 0 || len(down) > 0 {
			checks = append(checks, check{"services", "Не работают службы · " + strings.Join(down, ", "), failedAt.String(), len(down) > 0})
		}
	}
	var probes []probe
	if len(n.Inbounds) == 1 && n.Inbounds[0].Network == "tcp_relay" {
		cfg := n.Inbounds[0].Relay
		valid := cfg != nil && cfg.Valid() && cfg.ListenIP == n.Inbounds[0].Listen && strconv.Itoa(cfg.Port) == n.Inbounds[0].Port
		checks = append(checks, check{"inventory", "Проверьте назначение TCP-ретранслятора", now.String(), !valid})
		if valid {
			probes = append(probes, probe{Kind: "relay.inspect", RelayBackend: cfg.Backend, RelaySite: cfg.Site != nil, Payload: struct {
				tcprelay.Config
				Agent string `json:"axottle_expected_agent_id"`
			}{*cfg, n.AgentID}})
		}
	} else if len(n.Inbounds) > 0 {
		p := probe{Kind: "listener.inspect", Binds: map[target][]string{}}
		var targets []target
		invalid := false
		for _, i := range n.Inbounds {
			port, err := strconv.ParseUint(i.Port, 10, 16)
			if err != nil || port == 0 || strings.HasPrefix(i.Listen, "/") {
				invalid = true
				continue
			}
			proto := "tcp"
			switch i.Network {
			case "quic", "kcp", "mkcp", "hysteria", "hysteria2":
				proto = "udp"
			}
			t := target{uint16(port), proto}
			if _, ok := p.Binds[t]; !ok {
				targets = append(targets, t)
			}
			p.Binds[t] = append(p.Binds[t], i.Listen)
		}
		slices.SortFunc(targets, func(a, b target) int {
			if a.Port == b.Port {
				return strings.Compare(a.Protocol, b.Protocol)
			}
			return int(a.Port) - int(b.Port)
		})
		checks = append(checks, check{"inventory", "Не удалось проверить все входы Flow", now.String(), invalid || len(targets) > 64})
		if len(targets) > 0 && len(targets) <= 64 {
			opts := map[string]any{"targets": targets}
			if n.Origin != nil {
				p.Origin = true
				opts["selfsteal"] = n.Origin
				opts["axottle_expected_agent_id"] = n.AgentID
			}
			p.Payload = opts
			probes = append(probes, p)
		}
	}
	if wg || cli || psi {
		opts := map[string]any{}
		if cli {
			opts["backend"] = "cloudflare_proxy"
		} else if wg {
			opts["backend"] = "native_wireguard"
		}
		if n.Warp.Interface != "" {
			opts["interface"] = n.Warp.Interface
		}
		for key, raw := range map[string]string{"proxy_port": n.Warp.Port, "psiphon_port": n.Warp.PsiphonPort} {
			if port, err := strconv.ParseUint(raw, 10, 16); err == nil && port > 0 {
				opts[key] = port
			}
		}
		probes = append(probes, probe{Kind: "warp.status", Payload: opts, Warp: wg || cli, Psiphon: psi})
	}
	return checks, probes
}

type owner struct{ Process, Exe string }
type socket struct {
	Address string `json:"local_addr"`
	Owners  []owner
}

func (s socket) matches(t target, listen string) bool {
	host, port, err := net.SplitHostPort(s.Address)
	if err != nil || port != strconv.Itoa(int(t.Port)) {
		return false
	}
	got, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	want, err := netip.ParseAddr(strings.Trim(listen, "[]"))
	if listen == "" || listen == "*" {
		if !got.IsUnspecified() {
			return false
		}
	} else if err != nil || (want.Unmap() != got.Unmap() && !(want.IsUnspecified() && got.IsUnspecified() && got.Is6())) {
		return false
	}
	for _, o := range s.Owners {
		for _, name := range []string{o.Process, filepath.Base(o.Exe)} {
			if name == "xray" || name == "rw-core" || name == "xray-core" {
				return true
			}
		}
	}
	return false
}

func (p probe) evaluate(now time.Time, last, finished job) []check {
	return p.evaluateWithin(now, last, finished, resultTTL)
}
func (p probe) evaluateWithin(now time.Time, last, finished job, ttl time.Duration) []check {
	key := "probe." + p.Kind
	stalled := last.ID != "" && last.Finished.IsZero() && now.Sub(last.Created) > 3*time.Minute
	overdue := finished.ID == "" || now.Sub(finished.Created) > ttl
	if stalled || overdue {
		if !stalled && finished.ID == "" {
			return nil
		}
		// Several ticks seeing the same overdue task are one observation.
		// Confirm on a different task or another full service interval
		// without results, so a permanently stuck queue still alerts.
		id, overdueFor := finished.ID, now.Sub(finished.Created)-ttl
		if stalled {
			id, overdueFor = last.ID, now.Sub(last.Created)-3*time.Minute
		}
		interval := max((ttl-time.Minute)/2, time.Second)
		sample := fmt.Sprintf("stale/%s/%d", id, overdueFor/interval)
		return []check{{key, "Нет свежего результата " + p.Kind, sample, true}}
	}
	c := check{key, "Ошибка диагностики " + p.Kind, finished.ID, true}
	if p.Kind == "relay.inspect" {
		var res struct {
			Verified bool             `json:"verified"`
			Site     bool             `json:"site_ok"`
			Backend  tcprelay.Backend `json:"backend"`
		}
		c.Title = "TCP-ретранслятор · служба или TLS до моста не подтверждены"
		c.Failed = finished.Status != "succeeded" || json.Unmarshal(finished.Result, &res) != nil || !res.Verified || res.Backend.Effective() != p.RelayBackend.Effective()
		if p.RelaySite {
			return []check{c, {"probe.relay.site", "Локальная страница Relay · HTTP или HTTPS недоступны", finished.ID, finished.Status != "succeeded" || !res.Site}}
		}
		return []check{c}
	}
	if finished.Status != "succeeded" {
		return []check{c}
	}
	if p.Kind == "warp.status" {
		var r struct {
			Installed bool
			Status    string
			Psiphon   struct{ Installed, Connected bool }
		}
		if json.Unmarshal(finished.Result, &r) != nil || r.Status == "" {
			return []check{c}
		}
		c.Failed = false
		out := []check{c}
		if p.Warp {
			out = append(out, check{"warp", "WARP · выход через туннель не подтверждён", finished.ID, !r.Installed || r.Status != "connected"})
		}
		if p.Psiphon {
			out = append(out, check{"psiphon", "Psiphon · проверка через SOCKS не прошла", finished.ID, !r.Psiphon.Installed || !r.Psiphon.Connected})
		}
		return out
	}
	var r struct {
		Targets []struct {
			target
			Supported bool
			Sockets   []socket
		}
	}
	if json.Unmarshal(finished.Result, &r) != nil || len(r.Targets) == 0 {
		return []check{c}
	}
	var missing []string
	for t, binds := range p.Binds {
		for _, bind := range binds {
			found := false
			for _, v := range r.Targets {
				if v.target == t && v.Supported && slices.ContainsFunc(v.Sockets, func(s socket) bool { return s.matches(t, bind) }) {
					found = true
					break
				}
			}
			if !found {
				missing = append(missing, fmt.Sprintf("%d/%s", t.Port, t.Protocol))
			}
		}
	}
	slices.Sort(missing)
	c.Failed = false
	return []check{c, {"listeners", "Не подтверждены входы Xray · " + strings.Join(slices.Compact(missing), ", "), finished.ID, len(missing) > 0}}
}

func short(s string) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	return string(r[:min(len(r), 64)])
}
