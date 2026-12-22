package flowtools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/looksmm/AxottleV2-sdk/version"
)

const coreBinary = "/usr/local/lib/axottlev2/axottle"
const updateDir = "/var/lib/axottlev2-update"

// A separate systemd socket instance survives a restart of the unprivileged
// panel. A zero request reads status. Other requests can only select a build.
func RunPanelUpdater(ctx context.Context) error {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 || !archiveRelease() || installedBuild() <= 0 || version.EngineRequired != "embedded" {
		return errors.New("panel-updater requires the systemd release service")
	}
	conn, err := net.FileConn(os.Stdin)
	if err != nil {
		return err
	}
	defer conn.Close()
	if conn.LocalAddr().Network() != "unix" || conn.LocalAddr().String() != updateSocket {
		return errors.New("invalid update socket")
	}
	conn.SetDeadline(time.Now().Add(4 * time.Second))
	host, err := loadUpdateHost()
	if err != nil {
		return err
	}
	return handleUpdate(conn, updateDir, func(want updateRequest) error {
		return host.install(ctx, want)
	})
}

func readJob(dir string) (updateReply, error) {
	var reply updateReply
	b, err := os.ReadFile(filepath.Join(dir, "status.json"))
	if os.IsNotExist(err) {
		return reply, nil
	}
	if err != nil {
		return reply, err
	}
	err = json.Unmarshal(b, &reply)
	return reply, err
}

func saveJob(dir string, job updateReply) error {
	job.Updated = time.Now().UTC()
	stage := filepath.Join(dir, "status.new")
	data, err := json.Marshal(job)
	if err != nil {
		return err
	}
	if err = os.WriteFile(stage, data, 0600); err != nil {
		return err
	}
	return os.Rename(stage, filepath.Join(dir, "status.json"))
}

func handleUpdate(conn io.ReadWriter, dir string, install func(updateRequest) error) error {
	var want updateRequest
	dec := json.NewDecoder(io.LimitReader(conn, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&want); err != nil {
		return err
	}
	send := json.NewEncoder(conn).Encode
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	busy := errors.Is(err, syscall.EWOULDBLOCK)
	if err != nil && !busy {
		return err
	}
	job, err := readJob(dir)
	if err != nil {
		return err
	}
	if want == (updateRequest{}) {
		if job.Status == "running" && !busy {
			// The previous worker exited without reporting a final state.
			job.Status, job.Phase, job.Updated = "failed", "interrupted", time.Now().UTC()
			if err = saveJob(dir, job); err != nil {
				return err
			}
		}
		return send(job)
	}
	if busy || !newerVersion(want.Target, installedLabel()) || want.Sequence <= installedBuild() || want.Sequence > 999999 ||
		len(want.Commit) != 40 || len(want.Digest) != 64 {
		return send(updateReply{Status: "unavailable"})
	}
	job = updateReply{Status: "running", Phase: "running", Target: want.Target, Updated: time.Now().UTC()}
	if err = saveJob(dir, job); err != nil {
		return err
	}
	// Once committed, finish even if the requesting HTTP connection closes.
	_ = send(job)
	err = install(want)
	job.Status, job.Phase = "succeeded", "done"
	if err != nil {
		job.Status, job.Phase = "failed", "failed"
	}
	return errors.Join(err, saveJob(dir, job))
}

type updateHost struct {
	service, endpoint string
	snapshot          bool
}

func loadUpdateHost() (updateHost, error) {
	host := updateHost{service: os.Getenv("AXOTTLE_UPDATE_SERVICE")}
	if host.service == "" {
		host.service = "axottlev2.service"
	}
	if host.service != "axottlev2.service" && host.service != "axottle.service" {
		return host, errors.New("unsupported Core service")
	}
	port := os.Getenv("AXOTTLE_UPDATE_PORT")
	if port == "" {
		port = "8080"
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return host, errors.New("invalid Core port")
	}
	host.endpoint = "http://127.0.0.1:" + strconv.Itoa(int(n))
	host.snapshot = host.service == "axottle.service" || os.Getenv("AXOTTLE_UPDATE_SNAPSHOT") == "required"
	return host, nil
}

func (h updateHost) check(ctx context.Context, label, commit string) error {
	pid, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", h.service, "--property=MainPID", "--value").Output()
	if err != nil {
		return err
	}
	id, err := strconv.Atoi(strings.TrimSpace(string(pid)))
	if err != nil || id < 2 {
		return errors.New("Core is not running")
	}
	running, err := os.Stat(fmt.Sprintf("/proc/%d/exe", id))
	if err != nil {
		return err
	}
	current, err := os.Lstat(coreBinary)
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(running, current) {
		return errors.New("unexpected Core executable")
	}
	return checkHealth(ctx, h.endpoint, label, commit)
}

func checkHealth(ctx context.Context, endpoint, label, commit string) error {
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(path string, data any) error {
		r, err := http.NewRequestWithContext(ctx, "GET", endpoint+path, nil)
		if err != nil {
			return err
		}
		res, err := client.Do(r)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return fmt.Errorf("%s returned %d", path, res.StatusCode)
		}
		return json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(data)
	}
	var health struct {
		Component, Status string
		Product           string `json:"product_version"`
		Native            bool   `json:"native_engine"`
	}
	if err := get("/health", &health); err != nil {
		return err
	}
	if health.Component != "axottle" || health.Status != "ok" || !health.Native || health.Product != label {
		return errors.New("unexpected Core health")
	}
	var v struct{ Build struct{ Commit string } }
	if err := get("/api/v1/panel/version", &v); err != nil {
		return err
	}
	if v.Build.Commit != commit {
		return errors.New("unexpected Core revision")
	}
	return nil
}

func (h updateHost) restart(label, commit string) error {
	// Rollback has its own deadline even when the original request expired.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := exec.CommandContext(ctx, "/usr/bin/systemctl", "restart", h.service).Run(); err != nil {
		return err
	}
	for {
		err := h.check(ctx, label, commit)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Second):
		}
	}
}

func (h updateHost) install(ctx context.Context, want updateRequest) error {
	for _, path := range []string{"/usr", "/usr/local", "/usr/local/lib", filepath.Dir(coreBinary), coreBinary, updateDir} {
		st, err := os.Lstat(path)
		if err != nil || st.Mode()&os.ModeSymlink != 0 || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != 0 {
			return fmt.Errorf("untrusted update path %s", path)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 9*time.Minute)
	defer cancel()
	if err := h.check(ctx, installedLabel(), version.CurrentCommit()); err != nil {
		return err
	}
	file, err := stageRelease(ctx, want, filepath.Dir(coreBinary))
	if err != nil {
		return fmt.Errorf("stage release: %w", err)
	}
	defer os.Remove(file)
	if h.snapshot {
		if err := exec.CommandContext(ctx, "/usr/bin/systemctl", "start", "axottlev2-snapshot.service").Run(); err != nil {
			return fmt.Errorf("Core backup failed: %w", err)
		}
	}
	if err = h.check(ctx, installedLabel(), version.CurrentCommit()); err != nil {
		return err
	}
	return switchCore(coreBinary, file, func() error { return h.restart(want.Target, want.Commit) }, func() error { return h.restart(installedLabel(), version.CurrentCommit()) })
}

// Keep an inode of the working version before the atomic rename. Never
// change database files, service configuration, Agent or DNS during rollback.
func switchCore(current, candidate string, start, restore func() error) error {
	previous := current + ".previous"
	next := previous + ".new"
	if err := os.Remove(next); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Link(current, next); err != nil {
		return err
	}
	defer os.Remove(next)
	if err := os.Rename(next, previous); err != nil {
		return err
	}
	if err := os.Rename(candidate, current); err != nil {
		return err
	}
	if err := start(); err != nil {
		if rollback := os.Rename(previous, current); rollback != nil {
			return errors.Join(err, fmt.Errorf("restore Core: %w", rollback))
		}
		if rollback := restore(); rollback != nil {
			return errors.Join(err, fmt.Errorf("restart previous Core: %w", rollback))
		}
		return fmt.Errorf("previous Core restored: %w", err)
	}
	return nil
}
