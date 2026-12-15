package main

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRecoverStaleWarp(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	for _, tc := range []string{"stalled", "inactive", "unmanaged", "healthy", "temporary", "revived", "unknown", "two-peers", "blocked", "stopped", "no-state"} {
		t.Run(tc, func(t *testing.T) {
			dir := t.TempDir()
			p := nativePolicy{agentID: "test", nodeServices: true, WarpControl: &warpControl{Backend: "auto"}}
			w := newWarpRecovery(p, dir)
			p.warpRecovery = w
			w.managed = func(s string) bool { return s == "warp" }
			var sets, shows, curls int
			w.run = func(ctx context.Context, cmd string, args ...string) (string, bool) {
				switch cmd {
				case "systemctl":
					if !slices.Equal(args, []string{"is-active", "--", "wg-quick@warp.service"}) {
						t.Fatal(args)
					}
					if tc == "inactive" || tc == "stopped" && shows == 2 {
						return "inactive", false
					}
					return "active", true
				case "wg":
					if slices.Equal(args, []string{"set", "warp", "listen-port", "0"}) {
						sets++
						return "", tc != "blocked"
					}
					if !slices.Equal(args, []string{"show", "warp", "latest-handshakes"}) {
						t.Fatal(args)
					}
					shows++
					if tc == "unknown" {
						return "", false
					}
					if tc == "two-peers" {
						return "one 0\ntwo 0", true
					}
					if tc == "healthy" || tc == "revived" && shows == 3 {
						return "peer " + strconv.FormatInt(now.Unix(), 10), true
					}
					return "peer 0", true
				case "curl":
					curls++
					if !slices.Contains(args, "if!warp") {
						t.Fatal("unbound traffic")
					}
					if sets > 0 || tc == "temporary" && curls == 2 {
						return "warp=on\n", true
					}
					return "", false
				}
				t.Fatal(cmd)
				return "", false
			}
			tctx := t.Context()
			w.check(tctx, now)
			if shows != 0 || sets != 0 {
				t.Fatal("active before opt-in")
			}
			task := productionTask{Kind: "warp.recovery.set", Payload: json.RawMessage(`{"enabled":true}`)}
			if got := executeProductionTask(tctx, task, p); got.Status != "succeeded" {
				t.Fatal(got.Error)
			}
			if tc == "unmanaged" {
				w.managed = func(string) bool { return false }
			}
			if tc == "no-state" {
				w.path = dir + "/missing/file"
			}
			w.check(tctx, now)
			if sets != 0 {
				t.Fatal("one miss triggered recovery")
			}
			w.check(tctx, now.Add(time.Minute))
			if tc != "stalled" && tc != "blocked" {
				if sets != 0 {
					t.Fatalf("unexpected refresh for %s", tc)
				}
				return
			}
			if sets != 1 || w.state.LastAttempt == nil || (w.state.LastSuccess != nil) != (tc == "stalled") {
				t.Fatalf("wrong result %d %+v", sets, w.state)
			}
			reload := newWarpRecovery(p, dir)
			reload.managed = w.managed
			reload.run = w.run
			reload.check(tctx, now.Add(2*time.Minute))
			reload.check(tctx, now.Add(3*time.Minute))
			if !reload.state.Enabled || reload.state.LastAttempt == nil || sets != 1 {
				t.Fatal("restart lost cooldown")
			}
			var r = warpReport{Interface: "warp", Installed: true, Backend: "native_wireguard"}
			reload.report(&r)
			b, _ := json.Marshal(r)
			if r.Recovery == nil || !r.Recovery.Enabled || strings.Contains(string(b), "test") {
				t.Fatal("public recovery report")
			}
			p.agentID = "other"
			if newWarpRecovery(p, dir).state.Enabled {
				t.Fatal("carried permission across reenrollment")
			}
			if _, err := reload.configure([]byte(`{"enabled":false}`)); err != nil {
				t.Fatal(err)
			}
			reload.check(tctx, now.Add(time.Hour))
			reload.check(tctx, now.Add(2*time.Hour))
			if sets != 1 {
				t.Fatal("disabled recovery changed socket")
			}
		})
	}
}

func TestWarpRecoveryBoundToPolicy(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []nativePolicy{{}, {WarpControl: &warpControl{Backend: "auto"}}, {agentID: "node", nodeServices: true, WarpControl: &warpControl{Backend: "cloudflare_proxy"}}, {agentID: "node", nodeServices: true, WarpControl: &warpControl{Backend: "native_wireguard", Interface: "../x"}}} {
		if newWarpRecovery(p, dir) != nil {
			t.Fatal("ambiguous registration")
		}
		if r := executeProductionTask(t.Context(), productionTask{Kind: "warp.recovery.set", Payload: json.RawMessage(`{"enabled":true}`)}, p); r.Status != "failed" {
			t.Fatal("unprivileged task")
		}
	}
	w := newWarpRecovery(nativePolicy{nodeServices: true, agentID: "node", WarpControl: &warpControl{Backend: "auto"}}, dir)
	w.managed = func(string) bool { return false }
	for _, input := range []string{`{"enabled":true}`, `{}`, `{"enabled":null}`, `{"enabled":false,"interface":"other"}`} {
		if _, e := w.configure([]byte(input)); e == nil {
			t.Fatal(input)
		}
	}
	if _, err := os.Stat(w.path); !os.IsNotExist(err) {
		t.Fatal("unexpected state")
	}
}
