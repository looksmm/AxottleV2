package subpage

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func sampleServer() Server {
	return Server{Project: "p", Connection: "c", Target: "192.0.2.1", Origin: "192.0.2.2", Domain: "sub.example.org", Prefix: "app",
		TargetKey: "SHA256:" + strings.Repeat("a", 43), OriginKey: "SHA256:" + strings.Repeat("b", 43), Identity: "/private/key"}
}

func TestServerInventory(t *testing.T) {
	s := sampleServer()
	file := filepath.Join(t.TempDir(), "inventory")
	t.Setenv("AXOTTLE_SUBSCRIPTION_SERVER", file)
	data, _ := json.Marshal(s)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	v, err := LoadServer("p", "c")
	if err != nil || v == nil || *v != s {
		t.Fatal(err)
	}
	for _, x := range [][2]string{{"other", "c"}, {"p", "other"}} {
		if v, err = LoadServer(x[0], x[1]); v != nil || err != nil {
			t.Fatal("cross-project disclosure")
		}
	}
	if err = os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadServer("p", "c"); !errors.Is(err, ErrInventory) {
		t.Fatal("accepted readable config")
	}
	for _, ip := range []string{"127.0.0.1", "169.254.169.254", "10.0.0.1", "public.example", s.Origin} {
		s.Target = ip
		if s.valid() {
			t.Fatal("unexpected target", ip)
		}
	}
}

func TestServerActions(t *testing.T) {
	s := sampleServer()
	for _, tc := range []struct {
		name, op                       string
		fail, offline, stale, conflict bool
		want                           error
	}{
		{"monitor", "check", false, false, false, false, nil},
		{"new installation", "install", false, false, false, false, nil},
		{"update", "update", false, false, false, false, nil},
		{"cutover", "move", false, false, false, false, nil},
		{"outage", "move", false, true, false, false, ErrNotReady},
		{"probe failed", "move", true, false, false, false, ErrNotReady},
		{"stale version", "move", false, false, true, false, ErrChanged},
		{"unexpected IP", "move", false, false, false, true, ErrDNS},
		{"rollback during outage", "rollback", false, true, false, false, nil},
		{"arbitrary commands", "echo", false, false, false, false, ErrChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := s.Origin
			if tc.op == "rollback" {
				current = s.Target
			}
			rev := s.revision(current)
			if tc.stale {
				rev = "old"
			}
			if tc.conflict {
				current = "203.0.113.1"
			}
			var writes []string
			call := func(ctx context.Context, origin bool, op string) (remoteState, error) {
				if op != "check" && op != "status" {
					writes = append(writes, op)
				}
				if origin {
					switch op {
					case "move":
						current = s.Target
					case "rollback":
						current = s.Origin
					case "status":
					default:
						t.Fatal(op)
					}
					return remoteState{OriginReady: true, Healthy: !tc.fail, Checked: time.Now().Unix(), Current: current}, nil
				}
				if tc.offline {
					if tc.op == "rollback" {
						t.Fatal("rollback contacted target")
					}
					return remoteState{}, ErrRemote
				}
				return remoteState{Installed: true, HTTPS: true, Days: 2, Synced: true, Pages: 2}, nil
			}
			r, e := s.run(t.Context(), tc.op, rev, s.Domain, call)
			if !errors.Is(e, tc.want) {
				t.Fatalf("got %v want %v", e, tc.want)
			}
			if e != nil || tc.op == "check" {
				if len(writes) != 0 {
					t.Fatal(writes)
				}
			} else if len(writes) != 1 || writes[0] != tc.op || r.Current != current || r.Revision != s.revision(current) {
				t.Fatal(writes, r)
			}
		})
	}
}

func TestServerDoesNotPublishUnverified(t *testing.T) {
	s := sampleServer()
	for _, dst := range []remoteState{
		{}, {Installed: true, HTTPS: false, Days: 60, Synced: true, Pages: 4},
		{Installed: true, HTTPS: true, Days: 60, Synced: true},
		{Installed: true, HTTPS: true, Days: 60, Pages: 3},
		{Installed: true, HTTPS: true, Days: 0, Synced: true, Pages: 4},
	} {
		call := func(ctx context.Context, origin bool, op string) (remoteState, error) {
			if op == "status" {
				return remoteState{OriginReady: true, Current: s.Origin, Healthy: true, Checked: time.Now().Unix()}, nil
			}
			if op != "check" {
				t.Fatal("changed DNS")
			}
			return dst, nil
		}
		if _, e := s.run(t.Context(), "move", s.revision(s.Origin), s.Domain, call); !errors.Is(e, ErrNotReady) {
			t.Fatal(e)
		}
	}
}

func TestRoleInstallAndCutover(t *testing.T) {
	s := sampleServer()
	var phase string
	var moved, installs int
	call := func(ctx context.Context, origin bool, op string) (remoteState, error) {
		if origin {
			if op == "move" {
				moved++
				return remoteState{Current: s.Target}, nil
			}
			return remoteState{Current: s.Origin, Healthy: true, Checked: time.Now().Unix(), OriginReady: true}, nil
		}
		if op == "install" {
			installs++
			phase = "running"
		}
		// Even a full set of stale healthy metrics cannot make an unfinished job ready.
		return remoteState{Installation: phase, Installed: true, HTTPS: true, Days: 3, Synced: true, Pages: 1}, nil
	}
	run := func(action string) (Report, error) {
		return s.run(t.Context(), action, s.revision(s.Origin), s.Domain, call)
	}
	for _, step := range []string{"staged", "running", "failed"} {
		phase = step
		if r, err := run("check"); err != nil || r.Ready || r.Installation != step {
			t.Fatal(step, r, err)
		}
		if _, err := run("move"); !errors.Is(err, ErrNotReady) || moved != 0 {
			t.Fatal("premature cutover", err)
		}
	}
	if r, err := run("install"); err != nil || r.Ready || r.Installation != "running" || installs != 1 {
		t.Fatal(r, err)
	}
	phase = "unknown"
	if _, err := run("move"); !errors.Is(err, ErrRemote) || moved != 0 {
		t.Fatal("unknown phase", err)
	}
	phase = ""
	if r, err := run("check"); err != nil || !r.Ready || installs != 1 || moved != 0 {
		t.Fatal(r, err)
	}
	if r, err := run("move"); err != nil || r.Current != s.Target || moved != 1 {
		t.Fatal(r, err)
	}
}

func TestDeliveryPayloadBinding(t *testing.T) {
	s := sampleServer()
	s.Origin = "11.22.33.44"
	s.Target = "11.22.33.45"
	s.TargetKey = ""
	s.TargetNodeID = "n"
	s.TargetAgentID = "a"
	s.PageTokenFile = filepath.Join(t.TempDir(), "page")
	base := "https://panel.example.org/api/"
	if !s.valid() {
		t.Fatal("agent config rejected")
	}
	if _, err := s.Run(t.Context(), "check", "", ""); !errors.Is(err, ErrInventory) {
		t.Fatal("SSH fallback")
	}
	check, err := s.DeliveryPayload(false, "")
	if err != nil || strings.Contains(string(check), "Token") || strings.Contains(string(check), "PanelURL") {
		t.Fatal("checks must not use private settings")
	}
	if _, err := s.DeliveryPayload(true, base); !errors.Is(err, ErrInventory) {
		t.Fatal("missing credential accepted")
	}
	if err := os.WriteFile(s.PageTokenFile, []byte(`{"PanelURL":"https://panel.example.org","Token":"fixture-page"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeliveryPayload(true, base); err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{"https://other.example.org", "https://panel.example.org:443", "https://panel.example.org/path", "http://panel.example.org"} {
		if _, err := s.DeliveryPayload(true, url); !errors.Is(err, ErrInventory) {
			t.Fatal("accepted changed endpoint")
		}
	}
	before := s.revision(s.Origin)
	s.TargetEnrollment = "next"
	if s.revision(s.Origin) == before {
		t.Fatal("registration changed without invalidating confirmation")
	}
	for _, edit := range []func(*Server){
		func(c *Server) { c.TargetAgentID = "" }, func(c *Server) { c.TargetKey = sampleServer().TargetKey },
		func(c *Server) { c.PageTokenFile = "relative" }, func(c *Server) { c.CheckOnly = true },
		func(c *Server) { c.Target = "192.0.2.1" }, func(c *Server) { c.Prefix = "_axottle_probe_204" },
		func(c *Server) { c.Domain = "example.123" },
	} {
		c := s
		edit(&c)
		if c.valid() {
			t.Fatal("invalid agent inventory")
		}
	}
}

// Both transports must recheck the same observation after the target replies.
// synctest advances wall time without making the tests sleep in real time.
func TestServerOriginCheckLifetime(t *testing.T) {
	for _, transport := range []string{"ssh", "agent"} {
		for _, tc := range []struct {
			name, action                  string
			age, waitTarget, waitDNS      int64
			probeFailed, offline, missing bool
			changedAfterSwitch            bool
			fresh, ready, write           bool
		}{
			{name: "current", action: "check", fresh: true, ready: true},
			{name: "last valid second", action: "move", age: 659, fresh: true, ready: true, write: true},
			{name: "expired", action: "move", age: 660},
			{name: "old success", action: "check", age: 900},
			{name: "missing", action: "move", missing: true},
			{name: "future", action: "move", age: -1},
			{name: "future on arrival", action: "move", age: -1, waitTarget: 2},
			{name: "expired during check", action: "move", age: 659, waitTarget: 1},
			{name: "expired during status read", action: "check", age: 650, waitTarget: 20},
			{name: "still valid after wait", action: "move", age: 649, waitTarget: 10, fresh: true, ready: true, write: true},
			{name: "expired after switch", action: "move", age: 658, waitDNS: 3, write: true},
			{name: "new failed probe after switch", action: "move", age: 30, waitDNS: 2, fresh: true, changedAfterSwitch: true, write: true},
			{name: "recent failure", action: "move", age: 30, probeFailed: true, fresh: true},
			{name: "offline", action: "check", age: 658, waitTarget: 5, offline: true},
			{name: "rollback with stale report", action: "rollback", age: 700, offline: true, write: true},
		} {
			t.Run(transport+"/"+tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := sampleServer()
					if transport == "agent" {
						s.TargetKey, s.Origin, s.Target = "", "11.22.33.44", "11.22.33.45"
						s.TargetNodeID, s.TargetAgentID, s.PageTokenFile = "n", "a", "/fixture/page"
					}
					start := time.Now().Unix()
					checked := start - tc.age
					if tc.missing {
						checked = 0
					}
					current := s.Origin
					if tc.action == "rollback" {
						current = s.Target
					}
					writes, targets := 0, 0
					target := func(ctx context.Context, op string) (AgentStatus, TargetState, error) {
						targets++
						if tc.action == "rollback" || op != "check" {
							t.Fatal("unexpected target operation", op)
						}
						time.Sleep(time.Duration(tc.waitTarget) * time.Second)
						if tc.offline {
							return AgentStatus{State: "unavailable"}, TargetState{}, ErrRemote
						}
						return AgentStatus{State: "ready"}, TargetState{
							Domain: s.Domain, Target: s.Target, Origin: s.Origin, Prefix: s.Prefix,
							Installed: true, HTTPS: true, Days: 3, Synced: true, Pages: 1,
						}, nil
					}
					controller := func(ctx context.Context, origin bool, op string) (remoteState, error) {
						if !origin {
							if transport == "agent" {
								t.Fatal("agent mode contacted target via SSH")
							}
							_, state, err := target(ctx, op)
							return state, err
						}
						if op != "status" {
							if !tc.write || op != tc.action {
								t.Fatal("unexpected DNS write", op)
							}
							writes++
							current = s.Target
							if op == "rollback" {
								current = s.Origin
							}
							time.Sleep(time.Duration(tc.waitDNS) * time.Second)
							if tc.changedAfterSwitch {
								return remoteState{OriginReady: true, Checked: time.Now().Unix(), Current: current}, nil
							}
						}
						return remoteState{OriginReady: true, Healthy: !tc.probeFailed, Checked: checked, Current: current}, nil
					}
					var report Report
					var err, wantErr error
					if tc.action == "move" && !tc.write {
						wantErr = ErrNotReady
					}
					if transport == "agent" {
						report, err = s.runWithAgent(t.Context(), tc.action, s.revision(current), s.Domain, controller, target)
					} else {
						report, err = s.run(t.Context(), tc.action, s.revision(current), s.Domain, controller)
					}
					if !errors.Is(err, wantErr) || writes > 1 || (writes == 1) != tc.write || report.Current != current || report.Ready != tc.ready {
						t.Fatalf("unexpected result: writes=%d, error=%v, report=%+v", writes, err, report)
					}
					if (tc.action == "rollback" && targets != 0) || (tc.action != "rollback" && targets != 1) {
						t.Fatalf("checked target %d times", targets)
					}
					wantHealthy := tc.fresh && !tc.probeFailed && !tc.changedAfterSwitch
					if tc.changedAfterSwitch {
						checked = start + tc.waitDNS
					}
					wantUntil := int64(0)
					if tc.fresh {
						wantUntil = checked + 660
					}
					if report.Checked != checked || report.CheckedUntil != wantUntil || report.EvaluatedAt != start+tc.waitDNS+tc.waitTarget || report.Healthy != wantHealthy {
						t.Fatalf("unexpected report timestamps or health: %+v", report)
					}
				})
			})
		}
	}
}

func TestPageControllerStates(t *testing.T) {
	s := sampleServer()
	s.TargetNodeID = "n"
	var state remoteState
	var installs int
	call := func(ctx context.Context, origin bool, op string) (remoteState, error) {
		if origin {
			return remoteState{OriginReady: true, Current: s.Target}, nil
		}
		if op == "install" {
			installs++
			return remoteState{Installation: "running"}, nil
		}
		return state, nil
	}
	for code, detail := range map[string]string{"page_stopped": "остановлен", "page_unhealthy": "не прошёл"} {
		state = remoteState{Installed: true, Problem: code}
		report, err := s.run(t.Context(), "check", "", "", call)
		if err != nil || !report.Installed || report.Ready || !strings.Contains(report.Problem, detail) {
			t.Fatal(report, err)
		}
		if _, err = s.run(t.Context(), "install", s.revision(s.Target), s.Domain, call); err != ErrChanged {
			t.Fatal("unconfirmed replacement", err)
		}
	}
	state = remoteState{Installed: true, Installation: "update"}
	report, err := s.run(t.Context(), "install", s.revision(s.Target), s.Domain, call)
	if err != nil || installs != 1 || report.Installation != "running" {
		t.Fatal(report, err)
	}
}
