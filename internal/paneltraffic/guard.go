package paneltraffic

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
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
	case "active", "paused", "external", "unavailable":
		return v.State
	}
	return "unknown"
}

// A missing or unreadable local policy cannot pause the SSH jail.
func guardPaused(dir string) bool {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	file, err := openPolicy(root)
	if err != nil {
		return false
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > 2048 {
		return false
	}
	d := json.NewDecoder(io.LimitReader(file, 2049))
	d.DisallowUnknownFields()
	var v Settings
	return d.Decode(&v) == nil && d.Decode(&struct{}{}) == io.EOF && v.valid() && v.Paused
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
	state := syncGuard(managed, managed && guardPaused("/var/lib/axottlev2-core"), func(args ...string) bool {
		return exec.CommandContext(ctx, "/usr/bin/fail2ban-client", args...).Run() == nil
	})
	if err := writeFile(guardStatusFile, guardStatus{At: time.Now().Unix(), State: state}); err != nil {
		return err
	}
	return os.Chmod(guardStatusFile, 0640)
}
