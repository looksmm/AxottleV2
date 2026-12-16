// Package healthpolicy defines the global policy shared by Core, Watch and Xray.
package healthpolicy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

type Policy struct {
	Front       bool     `json:"https_enabled"`
	Peers       bool     `json:"peer_checks_enabled"`
	Pair        bool     `json:"socket_check_enabled"`
	FrontEvery  int      `json:"https_interval"`
	PeerEvery   int      `json:"peer_interval"`
	Failures    int      `json:"path_failures"`
	Recoveries  int      `json:"path_recoveries"`
	RepeatPaths bool     `json:"path_repeat_enabled"`
	Delta       int      `json:"path_delta"`
	History     int      `json:"path_history_days"`
	Scheduler   bool     `json:"scheduler_enabled"`
	Reach       int      `json:"node_reachability_interval"`
	Service     int      `json:"node_service_interval"`
	Tunnel      int      `json:"unit_synthetic_interval"`
	Days        int      `json:"metrics_retention_days"`
	Channels    []string `json:"notification_channels"`
}

func Default() Policy {
	return Policy{Scheduler: true, Reach: 60, Service: 120, Tunnel: 300, Days: 7, Channels: []string{"audit_log", "panel"},
		FrontEvery: 120, PeerEvery: 300, Failures: 3, Recoveries: 3, Delta: 10, History: 30}
}
func (p Policy) Has(channel string) bool { return slices.Contains(p.Channels, channel) }
func Seconds(n int) time.Duration        { return time.Duration(n) * time.Second }
func (p Policy) TunnelTTL() time.Duration {
	return max(15*time.Minute, Seconds(p.Tunnel)+5*time.Minute)
}

// Do not accept client-supplied runtime data. The old UI sends disabled AI
// and enabled alongside scheduler_enabled. Only scheduler_enabled is authoritative.
func (p Policy) Apply(raw []byte, patch bool) (Policy, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil || patch && len(fields) == 0 {
		return p, errors.New("expected health policy object")
	}
	for key, v := range fields {
		var dst any
		switch key {
		case "https_enabled":
			dst = &p.Front
		case "peer_checks_enabled":
			dst = &p.Peers
		case "socket_check_enabled":
			dst = &p.Pair
		case "https_interval":
			dst = &p.FrontEvery
		case "peer_interval":
			dst = &p.PeerEvery
		case "path_failures":
			dst = &p.Failures
		case "path_recoveries":
			dst = &p.Recoveries
		case "path_repeat_enabled":
			dst = &p.RepeatPaths
		case "path_delta":
			dst = &p.Delta
		case "path_history_days":
			dst = &p.History
		case "scheduler_enabled":
			dst = &p.Scheduler
		case "metrics_retention_days":
			dst = &p.Days
		case "node_reachability_interval":
			dst = &p.Reach
		case "node_service_interval":
			dst = &p.Service
		case "unit_synthetic_interval":
			dst = &p.Tunnel
		case "notification_channels":
			p.Channels = nil
			dst = &p.Channels
		case "ai_trigger_policy":
			if patch && string(v) != `"disabled"` {
				return p, errors.New("unsupported AI policy")
			}
			continue
		case "enabled":
			if _, ok := fields["scheduler_enabled"]; ok {
				if patch && string(v) != string(fields["scheduler_enabled"]) {
					return p, errors.New("conflicting scheduler flags")
				}
				continue
			}
			dst = &p.Scheduler
		default:
			if patch {
				return p, errors.New("unknown health setting")
			}
			continue
		}
		if string(v) == "null" || json.Unmarshal(v, dst) != nil {
			return p, fmt.Errorf("invalid %s", key)
		}
	}
	if !slices.Contains([]int{30, 60, 120, 300}, p.Reach) {
		return p, errors.New("invalid node_reachability_interval")
	}
	if !slices.Contains([]int{60, 120, 300, 600}, p.Service) {
		return p, errors.New("invalid node_service_interval")
	}
	if !slices.Contains([]int{300, 600, 900, 1800, 3600}, p.Tunnel) {
		return p, errors.New("invalid unit_synthetic_interval")
	}
	if !slices.Contains([]int{60, 120, 300, 600, 900}, p.FrontEvery) || !slices.Contains([]int{300, 600, 900, 1800, 3600}, p.PeerEvery) ||
		p.Failures < 1 || p.Failures > 10 || p.Recoveries < 1 || p.Recoveries > 10 || p.Delta < 1 || p.Delta > 100 || p.History < 1 || p.History > 90 {
		return p, errors.New("invalid availability policy")
	}
	if p.Days < 1 || p.Days > 90 {
		return p, errors.New("invalid metrics_retention_days")
	}
	channels := []string{"audit_log"}
	for _, ch := range p.Channels {
		if ch != "panel" && ch != "telegram" && ch != "audit_log" {
			return p, errors.New("invalid notification channel")
		}
		if !slices.Contains(channels, ch) {
			channels = append(channels, ch)
		}
	}
	slices.Sort(channels)
	p.Channels = channels
	return p, nil
}

type Reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func Load(ctx context.Context, db Reader) (Policy, string, error) {
	var raw []byte
	var at time.Time
	err := db.QueryRowContext(ctx, `SELECT value_json,updated_at FROM system_settings WHERE key='health.settings'`).Scan(&raw, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return Default(), "initial", nil
	}
	if err != nil {
		return Policy{}, "", err
	}
	p, err := Default().Apply(raw, false)
	return p, at.UTC().Format(time.RFC3339Nano), err
}

// Runtime contains only non-sensitive observations for the settings page.
type Runtime struct {
	TelegramRevision string    `json:"telegram_revision,omitempty"`
	ProbeTelegram    bool      `json:"probe_telegram_ready,omitempty"`
	AbuseTelegram    bool      `json:"abuse_telegram_ready,omitempty"`
	Scheduler        bool      `json:"scheduler_enabled"`
	AtReach          time.Time `json:"at_reach"`
	AtService        time.Time `json:"at_service"`
	AtTunnel         time.Time `json:"at_tunnel"`
	Count            int       `json:"count"`
	OK               int       `json:"ok"`
	Failed           int       `json:"failed"`
	Pending          int       `json:"pending"`
	Telegram         string    `json:"telegram,omitempty"`
	Running          bool      `json:"running,omitempty"`
	Error            bool      `json:"error,omitempty"`
}
