// Package hostsecurity collects aggregate health data about the Core host.
// The web server never opens the system journal or the Fail2Ban control socket.
package hostsecurity

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const SummaryPath = "/run/axottle-ssh/summary.json"
const maxEntries = 5000

type SSH struct {
	At       int64 `json:"at"`
	Failed   int   `json:"failed"`
	Accepted int   `json:"accepted"`
	Sources  int   `json:"sources"`
	Peak     int   `json:"peak"`
	Partial  bool  `json:"partial"`
	Fail2ban *bool `json:"fail2ban"`
	CrowdSec *bool `json:"crowdsec"`
}

func parseJournal(r io.Reader) (SSH, error) {
	var v SSH
	seen := map[netip.Addr]int{}
	// Only process a bounded number of journal entries. A cut-off or malformed
	// entry must never silently turn missing evidence into a healthy reading.
	limited := &io.LimitedReader{R: r, N: 8 << 20}
	scan := bufio.NewScanner(limited)
	for n := 0; scan.Scan(); n++ {
		if n >= maxEntries {
			v.Partial = true
			continue
		}
		var entry struct {
			Message string `json:"MESSAGE"`
		}
		if json.Unmarshal(scan.Bytes(), &entry) != nil || entry.Message == "" {
			v.Partial = true
			continue
		}
		msg := entry.Message
		if strings.HasPrefix(msg, "Accepted ") {
			v.Accepted++
			continue
		}
		if !strings.HasPrefix(msg, "Failed ") {
			continue
		}
		v.Failed++
		// Parse only the final address before the connection port. Never store
		// account names, addresses or journal lines in the exported summary.
		i := strings.LastIndex(msg, " from ")
		if i < 0 {
			v.Partial = true
			continue
		}
		host, _, ok := strings.Cut(msg[i+6:], " port ")
		ip, err := netip.ParseAddr(host)
		if !ok || err != nil {
			v.Partial = true
			continue
		}
		ip = ip.Unmap()
		seen[ip]++
		v.Peak = max(v.Peak, seen[ip])
	}
	if scan.Err() != nil || limited.N == 0 {
		return SSH{}, errors.New("SSH journal exceeds read limit")
	}
	v.Sources = len(seen)
	return v, nil
}

func active(ctx context.Context, unit string) *bool {
	err := exec.CommandContext(ctx, "/usr/bin/systemctl", "is-active", "--quiet", unit).Run()
	var e *exec.ExitError
	if err != nil && (!errors.As(err, &e) || e.ExitCode() != 3) {
		return nil
	}
	ok := err == nil
	return &ok
}

// CollectSSH is called only by the standalone systemd timer. Its service
// receives journal read permissions independently of the HTTP process.
func CollectSSH(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	at := time.Now().Unix()
	cmd := exec.CommandContext(ctx, "/usr/bin/journalctl", "--system", "--boot", "--since=-5min", "--no-pager", "-n", "5001", "--output=json", "--output-fields=MESSAGE", "_COMM=sshd", "_COMM=sshd-session", "_COMM=sshd-auth")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	v, err := parseJournal(pipe)
	if err != nil {
		cancel()
	}
	wait := cmd.Wait()
	if err != nil {
		return err
	}
	if wait != nil {
		return errors.New("cannot read SSH journal")
	}
	v.At = at
	v.Fail2ban = active(ctx, "fail2ban.service")
	if v.Fail2ban == nil || !*v.Fail2ban {
		if local := active(ctx, "axottlev2-fail2ban.service"); local != nil {
			v.Fail2ban = local
		}
	}
	v.CrowdSec = active(ctx, "crowdsec.service")
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return publish(SummaryPath, v)
}

func publish(path string, v SSH) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".ssh-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if err == nil {
		err = f.Chmod(0640)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func ReadSSH(path string, now int64) *SSH {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 2048 {
		return nil
	}
	var v SSH
	d := json.NewDecoder(io.LimitReader(f, 2049))
	d.DisallowUnknownFields()
	if d.Decode(&v) != nil || d.Decode(&struct{}{}) != io.EOF || v.At > now || v.At < now-150 ||
		v.Failed < 0 || v.Accepted < 0 || v.Failed > maxEntries || v.Accepted > maxEntries-v.Failed ||
		v.Sources < 0 || v.Sources > v.Failed || v.Peak < 0 || v.Peak > v.Failed {
		return nil
	}
	return &v
}
