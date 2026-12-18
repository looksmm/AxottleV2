package nativeengine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"filippo.io/age"
)

// Only the host administrator can bind a project and connection to local
// services. The panel cannot supply paths, Compose arguments or PG credentials.
type inspectorHost struct {
	Compose, Service, Source, Target, Directory, Key string
}

var serviceAlias = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$")
var snapshotName = regexp.MustCompile("^rw-[0-9]{8}T[0-9]{6}-[a-f0-9]{16}[.]age$")
var hostUnavailable = errors.New("resource unavailable")

func inspectHost(project, id string) inspectorHost {
	base := os.Getenv("AXOTTLE_INSPECTOR_DIR")
	if !filepath.IsAbs(base) || !serviceAlias.MatchString(project) || !serviceAlias.MatchString(id) {
		return inspectorHost{}
	}
	f, err := os.Open(filepath.Join(base, project, id+".json"))
	if err != nil {
		return inspectorHost{}
	}
	defer f.Close()
	var h inspectorHost
	if json.NewDecoder(io.LimitReader(f, 8192)).Decode(&h) != nil {
		return inspectorHost{}
	}
	// Keep separate identity directories even when operators share a base path.
	if filepath.IsAbs(h.Directory) {
		h.Directory = filepath.Join(h.Directory, project, id)
	}
	return h
}

func (h inspectorHost) composeReady() bool {
	if !filepath.IsAbs(h.Compose) || !serviceAlias.MatchString(h.Service) {
		return false
	}
	info, err := os.Stat(h.Compose)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	_, err = exec.LookPath("docker")
	return err == nil
}

type limitedReport struct{ buf bytes.Buffer }

func (b *limitedReport) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > 128<<10 {
		return 0, hostUnavailable
	}
	return b.buf.Write(p)
}
func (h inspectorHost) compose(ctx context.Context, args ...string) (string, error) {
	limit := 8 * time.Second
	if len(args) > 0 && (args[0] == "stop" || args[0] == "restart" || args[0] == "start") {
		limit = 35 * time.Second
	}
	child, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	args = append(append([]string{"compose", "-f", h.Compose}, args...), h.Service)
	cmd := exec.CommandContext(child, "docker", args...)
	cmd.WaitDelay = time.Second
	var log limitedReport
	cmd.Stdout = &log
	if err := cmd.Run(); err != nil {
		return "", hostUnavailable
	}
	return strings.TrimSpace(log.buf.String()), nil
}
func (h inspectorHost) state(ctx context.Context) string {
	result, err := h.compose(ctx, "ps", "--all", "--format", "{{.State}}")
	if err == nil {
		switch result {
		case "running", "exited", "created", "paused", "restarting", "dead":
			return result
		}
	}
	return "unknown"
}

var logLevel = regexp.MustCompile(`(?i)\b(error|fatal|panic|warn|warning|info|debug)\b`)
var logTime = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d`)

func (h inspectorHost) log(ctx context.Context) ([]string, error) {
	raw, err := h.compose(ctx, "logs", "--no-color", "--no-log-prefix", "--timestamps", "--tail", "60")
	if err != nil {
		return nil, err
	}
	lines := []string{}
	for _, line := range strings.Split(raw, "\n") {
		if line == "" {
			continue
		}
		level := strings.ToUpper(logLevel.FindString(line))
		if level == "" {
			level = "EVENT"
		}
		lines = append(lines, strings.TrimSpace(logTime.FindString(line)+" "+level))
		if len(lines) == 60 {
			break
		}
	}
	return lines, nil
}

func (h inspectorHost) apply(ctx context.Context, action string) error {
	before := h.state(ctx)
	if before == "unknown" {
		return hostUnavailable
	}
	want := "running"
	switch action {
	case "stop":
		want = "exited"
	case "restart":
		if before != "running" {
			return hostUnavailable
		}
	case "start":
	default:
		return hostUnavailable
	}
	if action != "restart" && before == want {
		return nil
	}
	if _, err := h.compose(ctx, action); err != nil {
		return err
	}
	for i := 0; i < 8; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		if h.state(ctx) == want {
			return nil
		}
	}
	return hostUnavailable
}

func (h inspectorHost) key() (string, error) {
	if !filepath.IsAbs(h.Key) {
		return "", hostUnavailable
	}
	info, err := os.Lstat(h.Key)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 1024 {
		return "", hostUnavailable
	}
	data, err := os.ReadFile(h.Key)
	if err != nil || len(bytes.TrimSpace(data)) < 32 {
		return "", hostUnavailable
	}
	return strings.TrimSpace(string(data)), nil
}

func (h inspectorHost) backupReady() bool {
	if !filepath.IsAbs(h.Directory) || !serviceAlias.MatchString(h.Source) {
		return false
	}
	_, err := h.key()
	if err != nil {
		return false
	}
	_, err = exec.LookPath("pg_dump")
	return err == nil
}
func (h inspectorHost) restoreReady() bool {
	if !h.backupReady() || !serviceAlias.MatchString(h.Target) || h.Target == h.Source {
		return false
	}
	for _, name := range []string{"pg_restore", "createdb", "dropdb", "psql"} {
		if _, err := exec.LookPath(name); err != nil {
			return false
		}
	}
	return true
}
func (h inspectorHost) archives() []string {
	files, _ := os.ReadDir(h.Directory)
	out := []string{}
	for i := len(files) - 1; i >= 0 && len(out) < 50; i-- {
		f := files[i]
		if f.Type().IsRegular() && snapshotName.MatchString(f.Name()) {
			out = append(out, f.Name())
		}
	}
	return out
}
func (h inspectorHost) contains(name string) bool {
	for _, file := range h.archives() {
		if file == name {
			return true
		}
	}
	return false
}

func (h inspectorHost) dump(ctx context.Context) (string, error) {
	key, err := h.key()
	if err != nil || !h.backupReady() {
		return "", hostUnavailable
	}
	recipient, err := age.NewScryptRecipient(key)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(h.Directory, 0700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(h.Directory, ".pending-")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	stream, err := age.Encrypt(file, recipient)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "pg_dump", "-w", "-Fc", "--no-owner", "--no-acl", "--dbname=service="+h.Source)
	cmd.Stdout = stream
	if err = cmd.Run(); err != nil {
		return "", err
	}
	if stream.Close() != nil || file.Sync() != nil || file.Close() != nil {
		return "", hostUnavailable
	}
	name := "rw-" + time.Now().UTC().Format("20060102T150405") + "-" + randomHex(8) + ".age"
	if err = os.Rename(file.Name(), filepath.Join(h.Directory, name)); err != nil {
		return "", err
	}
	return name, nil
}

func (h inspectorHost) restore(ctx context.Context, name string) (string, error) {
	key, err := h.key()
	if err != nil || !h.restoreReady() || !h.contains(name) {
		return "", hostUnavailable
	}
	file, err := os.Open(filepath.Join(h.Directory, name))
	if err != nil {
		return "", err
	}
	defer file.Close()
	identity, err := age.NewScryptIdentity(key)
	if err != nil {
		return "", err
	}
	identity.SetMaxWorkFactor(19)
	stream, err := age.Decrypt(file, identity)
	if err != nil {
		return "", err
	}
	// Authenticate the entire file before creating a destination database.
	tmp, err := os.CreateTemp(h.Directory, ".check-")
	if err != nil {
		return "", err
	}
	defer tmp.Close()
	if err = os.Remove(tmp.Name()); err != nil {
		return "", err
	}
	if _, err = io.Copy(tmp, stream); err != nil {
		return "", err
	}
	check := exec.CommandContext(ctx, "pg_restore", "--list")
	check.Stdin = tmp
	if _, err = tmp.Seek(0, 0); err != nil || check.Run() != nil {
		return "", hostUnavailable
	}
	if _, err = tmp.Seek(0, 0); err != nil {
		return "", err
	}
	db := "axottle_verify_" + randomHex(10)
	maint := "--maintenance-db=service=" + h.Target
	if err = exec.CommandContext(ctx, "createdb", "-w", maint, "--template=template0", db).Run(); err != nil {
		return "", err
	}
	dest := "service=" + h.Target + " dbname=" + db
	restore := exec.CommandContext(ctx, "pg_restore", "-w", "--no-owner", "--no-acl", "--exit-on-error", "--single-transaction", "--dbname="+dest)
	restore.Stdin = tmp
	err = restore.Run()
	if err == nil {
		out, e := exec.CommandContext(ctx, "psql", "-X", "-w", "-At", "--dbname="+dest, "-c", "SELECT current_database() WHERE EXISTS(SELECT FROM pg_catalog.pg_tables WHERE schemaname='public')").Output()
		if e == nil && strings.TrimSpace(string(out)) == db {
			return db, nil
		}
	}
	cleanup, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if exec.CommandContext(cleanup, "dropdb", "-w", maint, db).Run() != nil {
		return db, hostUnavailable
	}
	return "", hostUnavailable
}
