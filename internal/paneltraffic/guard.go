package paneltraffic

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Only the isolated systemd job runs this command. Neither the executable,
// jail name, config directory nor the arguments come from the HTTP request.
const guardStatusFile = "/run/axottlev2-guard/status.json"
const managedJail = "axottlev2-sshd"

type guardStatus struct {
	At    int64  `json:"at"`
	State string `json:"state"`
}

func readGuardStatus(path string, now int64) string {
	var v guardStatus
	if loadFile(path, &v) != nil || v.At > now || v.At < now-90 {
		return "unknown"
	}
	switch v.State {
	case "active", "paused", "external", "unavailable", "optin_off", "optin_on", "optin_error":
		return v.State
	}
	return "unknown"
}

// A missing or unreadable local policy cannot pause the SSH jail.
func guardPaused(dir string) bool {
	v, ok := guardPolicy(dir)
	return ok && v.Paused
}

func guardPolicy(dir string) (Settings, bool) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Settings{}, false
	}
	defer root.Close()
	file, err := openPolicy(root)
	if err != nil {
		return Settings{}, false
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > 2048 {
		return Settings{}, false
	}
	d := json.NewDecoder(io.LimitReader(file, 2049))
	d.DisallowUnknownFields()
	var v Settings
	if d.Decode(&v) != nil || d.Decode(&struct{}{}) != io.EOF || !v.valid() {
		return Settings{}, false
	}
	return v, true
}

// An upgraded host can provision a separate, initially stopped service.
// Only an explicit preference can start it. Never control the host's own jail.
func syncOptIn(dir, state string, control func(string) bool, ready func() bool) string {
	v, valid := guardPolicy(dir)
	switch state {
	case "active":
		if !valid {
			return "optin_error"
		}
		if !v.Fail2Ban {
			if control("stop") {
				return "optin_off"
			}
			return "optin_error"
		}
	case "inactive", "failed":
		if !valid || !v.Fail2Ban {
			return "optin_off"
		}
		if !control("start") {
			return "optin_error"
		}
	default:
		return "optin_error"
	}
	if ready() {
		return "optin_on"
	}
	return "optin_error"
}

func optInStatus(ctx context.Context) string {
	const unit = "axottlev2-fail2ban.service"
	const ctl = "/usr/bin/systemctl"
	const base = "/usr/local/lib/axottlev2/fail2ban"
	if exec.CommandContext(ctx, ctl, "is-active", "--quiet", "fail2ban.service").Run() == nil {
		return "external"
	}
	out, err := exec.CommandContext(ctx, ctl, "show", "-p", "ActiveState", "--value", unit).Output()
	if err != nil {
		return "optin_error"
	}
	return syncOptIn("/var/lib/axottlev2-core", strings.TrimSpace(string(out)), func(action string) bool {
		return exec.CommandContext(ctx, ctl, action, unit).Run() == nil
	}, func() bool {
		for i := 0; i < 4 && ctx.Err() == nil; i++ {
			cmd := exec.CommandContext(ctx, "/usr/bin/python3", "-BP", base+"/usr/bin/fail2ban-client",
				"-c", base+"/etc/fail2ban", "-s", "/run/axottlev2-fail2ban/control.sock", "status", managedJail)
			cmd.Env = []string{"PYTHONPATH=" + base + "/usr/lib/python3/dist-packages", "PATH=/usr/sbin:/usr/bin"}
			if cmd.Run() == nil {
				return true
			}
			time.Sleep(300 * time.Millisecond)
		}
		return false
	})
}

func syncGuard(managed, paused bool, run func(...string) bool) string {
	if managed && run("status", managedJail) {
		idle, state := "off", "active"
		if paused {
			idle, state = "on", "paused"
		}
		if run("set", managedJail, "idle", idle) {
			return state
		}
		return "unavailable"
	}
	if run("status", "sshd") {
		return "external"
	}
	return "unavailable"
}

func SyncGuard(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	marker, err := os.ReadFile("/etc/axottlev2/managed-ssh")
	managed := err == nil && string(marker) == managedJail+"\n"
	var state string
	if err == nil && string(marker) == managedJail+" opt-in\n" {
		state = optInStatus(ctx)
	} else {
		state = syncGuard(managed, managed && guardPaused("/var/lib/axottlev2-core"), func(args ...string) bool {
			return exec.CommandContext(ctx, "/usr/bin/fail2ban-client", args...).Run() == nil
		})
	}
	if err := writeFile(guardStatusFile, guardStatus{At: time.Now().Unix(), State: state}); err != nil {
		return err
	}
	return os.Chmod(guardStatusFile, 0640)
}
