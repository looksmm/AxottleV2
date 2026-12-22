package nativeengine

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSubscriptionSetup(t *testing.T) {
	q := setupRequest{setupSSH: setupSSH{IP: "1.2.3.4", Port: 22}, Name: "SUB-1", Mode: "subscription", Domain: " Sub.Example.org. ", Conn: "c", DNS: "manual", Cert: "none"}
	if !q.normalize() || !q.valid() || q.Domain != "sub.example.org" {
		t.Fatal("valid delivery setup rejected")
	}
	if canSetupSubscription(&Operator{Permissions: []string{"*"}}) || canSetupSubscription(&Operator{IsBootstrapSuperuser: true}) ||
		!canSetupSubscription(&Operator{IsBootstrapSuperuser: true, Permissions: []string{"*"}}) {
		t.Fatal("only the owner can prepare a subscription host")
	}
	if kind, runtime := q.nodeRole(); kind != "subscription" || runtime != "subscription_page" {
		t.Fatal(kind, runtime)
	}
	for _, domain := range []string{q.Domain, "", "  "} {
		job := setupJob{q: q}
		job.q.Domain = domain
		if !job.q.normalize() || !job.q.valid() || job.q.Domain != strings.TrimSpace(domain) {
			t.Fatalf("unexpected domain for %q: %q", domain, job.q.Domain)
		}
		var steps []string
		for _, step := range job.steps() {
			steps = append(steps, step.kind)
		}
		if got := strings.Join(steps, ","); got != "subscription.prepare,agent.dependencies,agent.ssh_install,agent.await_heartbeat" || job.deferred() {
			t.Fatal("unexpected subscription installation steps", got)
		}
	}
	for name, modify := range map[string]func(*setupRequest){
		"no connection":           func(q *setupRequest) { q.Conn = "" },
		"root":                    func(q *setupRequest) { q.Domain = " . " },
		"adoption without domain": func(q *setupRequest) { q.Domain, q.adopt = "", &subscriptionAdoption{} },
		"pool without connection": func(q *setupRequest) { q.Domain, q.Conn = "", "" },
		"pool TLS":                func(q *setupRequest) { q.Domain, q.Cert = "", "auto_issue" },
		"pool cloudflare":         func(q *setupRequest) { q.Domain, q.DNS = "", "cloudflare_auto" },
		"path":                    func(q *setupRequest) { q.Domain = "sub.example.org/sub" },
		"numeric TLD":             func(q *setupRequest) { q.Domain = "sub.123" },
		"IPv6":                    func(q *setupRequest) { q.IP = "2001:4860::1" },
		"nonpublic":               func(q *setupRequest) { q.IP = "192.88.99.22" },
		"SSH on 80":               func(q *setupRequest) { q.Port = 80 },
		"SSH on 443":              func(q *setupRequest) { q.Port = 443 },
		"Remote node":             func(q *setupRequest) { q.Node = "n" },
		"Primary":                 func(q *setupRequest) { q.Primary = true },
		"Profile":                 func(q *setupRequest) { q.Profile = "p" },
		"Inbounds":                func(q *setupRequest) { q.Inbounds = []string{"a"} },
		"Worker port":             func(q *setupRequest) { q.NodePort = 8443 },
		"TLS":                     func(q *setupRequest) { q.Cert = "auto_issue" },
		"Cloudflare":              func(q *setupRequest) { q.DNS = "cloudflare_auto" },
		"Firewall":                func(q *setupRequest) { q.UFW = true },
		"Relay":                   func(q *setupRequest) { q.RelayTarget = "n" },
		"CDN":                     func(q *setupRequest) { q.CDN = "cdn.example.org" },
	} {
		invalid := q
		modify(&invalid)
		if invalid.normalize() && invalid.valid() {
			t.Error("accepted", name)
		}
	}
}

// Run the actual shell checks against a temporary tree with stand-ins for
// system tools. No local or remote service is contacted or configured.
func TestSubscriptionPackages(t *testing.T) {
	for _, tc := range []struct {
		mode    string
		code    int
		install bool
	}{
		{"check", 0, false}, {"fresh", 0, true}, {"prepared", 0, false}, {"ubuntu22", 81, false},
		{"foreign", 80, false}, {"ip", 82, false}, {"tcp80", 83, false}, {"tcp443v6", 83, false},
		{"docker-stopped", 84, false}, {"docker-context", 84, false}, {"docker-in-use", 84, false},
		{"python", 85, false}, {"compose", 85, false}, {"compose-flags", 85, false},
		{"apt", 86, true}, {"enable", 87, true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			bin := t.TempDir()
			write := func(file, body string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(bin, file), []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
			}
			tool := func(file, body string) { write(file, "#!/bin/bash\nset -eu\n"+body) }
			write("os-release", "ID=ubuntu\nVERSION_ID=24.04\n")
			if tc.mode == "ubuntu22" {
				write("os-release", "ID=ubuntu\nVERSION_ID=22.04\n")
			}
			if tc.mode == "foreign" {
				write("inventory", "{}")
			}
			write("tcp", "0: 00000000:0016 00000000:0000 0A 0\n")
			if tc.mode == "tcp80" {
				write("tcp", "1: 00000000:0050 00000000:0000 0A 0\n")
			}
			if tc.mode == "tcp443v6" {
				write("tcp6", "1: 00000000000000000000000000000000:01BB 00000000:0000 0A 0\n")
			}
			tool("hostname", `if [[ $MODE == ip ]]; then echo 1.2.3.45; else echo '10.0.0.1 1.2.3.4 '; fi`)
			tool("systemctl", `case "$1" in
 show) echo not-found ;;
 is-active|is-enabled) [[ $MODE != docker-stopped ]] ;;
 enable) echo "$*" >> "$PATH/actions"; [[ $MODE != enable ]] ;;
 *) exit 99 ;;
esac`)
			tool("apt-get", `echo "$*" >> "$PATH/actions"
case " $* " in
 *" update "*) exit 0 ;;
 *" install "*) [[ $MODE != apt ]] || exit 1
 /bin/ln -s "$PATH/docker-stub" "$PATH/docker"
 /bin/ln -s "$PATH/python-stub" "$PATH/python3" ;;
 *) exit 99 ;;
esac`)
			tool("python-stub", `[[ $MODE != python ]]`)
			tool("docker-stub", `case "$*" in
 "context inspect "*) if [[ $MODE == docker-context ]]; then echo tcp://external; else echo unix:///var/run/docker.sock; fi ;;
 "--host unix:///var/run/docker.sock ps -aq") if [[ $MODE == docker-in-use ]]; then echo existing; fi ;;
 "--host unix:///var/run/docker.sock volume ls -q") exit 0 ;;
 "compose version"*) if [[ $MODE == compose ]]; then echo 2.16.0; else echo 2.24.0; fi ;;
 "compose up --help") echo '--pull --wait-timeout' ;;
 "compose pull --help") if [[ $MODE != compose-flags ]]; then echo --policy; fi ;;
 *) exit 99 ;;
esac`)
			if tc.mode != "check" && !tc.install {
				for tool, stub := range map[string]string{"docker": "docker-stub", "python3": "python-stub"} {
					if err := os.Symlink(filepath.Join(bin, stub), filepath.Join(bin, tool)); err != nil {
						t.Fatal(err)
					}
				}
			}
			rewrite := strings.NewReplacer(
				"/etc/os-release", bin+"/os-release", "/etc/axottle-subscription.json", bin+"/inventory",
				"/etc/", bin+"/etc/", "/opt/", bin+"/opt/", "/usr/local/", bin+"/local/",
				"/usr/bin/", bin+"/", "/var/lib/", bin+"/lib/", " -e /var/run/", " -e "+bin+"/run/",
				"/proc/net/", bin+"/",
			)
			cmd := exec.Command("/bin/bash", "-c", "set -eu\n"+rewrite.Replace(sshSubscription))
			cmd.Env = []string{"PATH=" + bin, "MODE=" + tc.mode}
			phase := "prepare"
			if tc.mode == "check" {
				phase = "check"
			}
			cmd.Stdin = strings.NewReader(phase + "\n1.2.3.4\n")
			output, err := cmd.CombinedOutput()
			var fail *exec.ExitError
			if (tc.code == 0 && err != nil) || (tc.code != 0 && (!errors.As(err, &fail) || fail.ExitCode() != tc.code)) {
				t.Fatalf("want exit %d, got %v (%s)", tc.code, err, output)
			}
			if strings.Contains(string(output), "AXO_SUB_READY") != (phase == "prepare" && tc.code == 0) {
				t.Fatal("wrong readiness", string(output))
			}
			actions, _ := os.ReadFile(filepath.Join(bin, "actions"))
			if !tc.install && len(actions) > 0 {
				t.Fatal("unexpected mutation", string(actions))
			}
			if tc.install && !strings.Contains(string(actions), "--no-remove --no-upgrade python3 docker.io docker-compose-v2\n") {
				t.Fatal("unexpected installation", string(actions))
			}
			if tc.mode == "fresh" && !strings.HasSuffix(string(actions), "enable --now docker.service\n") {
				t.Fatal("service not enabled")
			}
		})
	}
}
