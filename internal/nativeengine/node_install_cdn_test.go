package nativeengine

import (
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-sdk/cdnsite"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

func TestCDNInstallation(t *testing.T) {
	q := setupRequest{Mode: "create_new", Primary: true, CDN: "Edge.example.org", Domain: "Origin.example.org", Name: "CDN-1", Conn: "abc123456", UFW: true, APIFrom: []netip.Addr{netip.MustParseAddr("1.2.3.4")}, Cert: "auto_issue", DNS: "manual", NodePort: 2222, setupSSH: setupSSH{IP: "2.3.4.5", Port: 22}}
	if !q.normalize() || !q.valid() {
		t.Fatal("rejected CDN role")
	}
	if q.CDNSite != "huelab" {
		t.Fatal(q.CDNSite)
	}
	q.CDNSite = "textbench"
	if !q.validCDN() {
		t.Fatal("valid selection rejected")
	}
	if strings.Contains(installCDN, "CDN origin is ready") || !strings.Contains(installCDN, "location ^~ $endpoint/") {
		t.Fatal("invalid origin template")
	}
	q.Inbounds = []string{"primary"}
	j := setupJob{q: q, node: "abc"}
	var steps []string
	for _, step := range j.steps() {
		steps = append(steps, step.kind)
	}
	if strings.Join(steps, " ") != "agent.dependencies cdn.prepare agent.ssh_install agent.await_heartbeat ufw.bootstrap cert.auto_issue cdn.publish cdn.site remnanode.install remnawave.create_node remnawave.verify_online" || !strings.Contains(j.domainConfig(), "edge.example.org") {
		t.Fatal(steps)
	}
	for _, change := range []func(*setupRequest){func(q *setupRequest) { q.CDNSite = "unavailable" }, func(q *setupRequest) { q.CDN = q.Domain }, func(q *setupRequest) { q.CDN = "http://bad.example" }, func(q *setupRequest) { q.Primary = false }, func(q *setupRequest) { q.Cert = "none" }, func(q *setupRequest) { q.Inkdown = true }, func(q *setupRequest) { q.Standby = true }, func(q *setupRequest) { q.UFW = false }, func(q *setupRequest) { q.APIFrom = nil }, func(q *setupRequest) { q.NodePort = 9003 }, func(q *setupRequest) { q.Port = 443 }, func(q *setupRequest) { q.Mode = "relay" }} {
		bad := q
		change(&bad)
		if bad.validCDN() {
			t.Fatal("invalid settings accepted")
		}
	}
}

func TestCDNExpiry(t *testing.T) {
	for _, tc := range []struct {
		end string
		ok  bool
	}{{"2099-01-02T03:04:05Z", true}, {"expired", false}, {"2001-01-01T00:00:00Z", false}, {"2099-01-02T03:04:05Z\nother", false}} {
		report := make(setupTail, 128)
		report.Write([]byte(strings.Repeat("x", 130) + "AXO_EXPIRY=" + tc.end + "\nAXO_CDN_OK\n"))
		if _, err := cdnExpiry(report); (err == nil) != tc.ok {
			t.Fatal(tc.end, err)
		}
	}
}

// Run the actual publish script against a temporary distro layout. Mock the
// package inventory, TLS and service calls, but keep the Linux file operations.
func TestCDNAccessLog(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the installer requires Linux flock and GNU coreutils")
	}
	const stock = "error_log /var/log/nginx/error.log;\nhttp {\n\taccess_log /var/log/nginx/access.log;\n}\n"
	const tools = `
dpkg-query() {
    if [[ "$*" == *nginx-common* ]]; then
        echo " $main $stock_digest"
    else
        echo "$version"
    fi
}
openssl() { return 0; }
step() {
    if [[ "$failure" == "$1" && -f "$conf" ]]; then
        echo "$1" > "$fixture/failed"
        return 1
    fi
}
nginx() { step syntax; }
systemctl() { step reload; }
curl() { step probe && echo "$endpoint:ready"; }
sleep() { :; }
`
	y := flowconfig.NewYandexOrigin("node", "origin.example.org", "edge.example.org")
	for _, scenario := range []string{"stock", "http2", "custom", "syntax", "reload", "probe"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "conf.d"), 0755); err != nil {
				t.Fatal(err)
			}
			main := filepath.Join(dir, "nginx.conf")
			base := stock
			version := "1.24.0"
			if scenario == "http2" {
				version = "1.26.0"
				base = strings.Replace(stock, "access.log;", "access.log combined;", 1)
			}
			before := base
			if scenario == "custom" {
				before += "# operator edit\n"
			}
			if err := os.WriteFile(main, []byte(before), 0640); err != nil {
				t.Fatal(err)
			}
			script := strings.NewReplacer("/etc/nginx", "$fixture", "/run/axottle-cdn.lock", "$fixture/lock").Replace(installCDN)
			cmd := exec.Command("bash", "-c", tools+script)
			cmd.Env = []string{"fixture=" + dir, "failure=" + scenario, "version=" + version,
				"stock_digest=" + cdnPackageDigest(t, base)}
			cmd.Stdin = strings.NewReader("publish\n" + y.Origin + "\n" + y.Address + "\n" + y.Path + "\n")
			result, err := cmd.CombinedOutput()
			read := func(name string) string {
				b, e := os.ReadFile(name)
				if e != nil {
					t.Fatal(e)
				}
				return string(b)
			}
			vhost := filepath.Join(dir, "conf.d", "axottle-cdn-"+y.Origin+".conf")
			if info, e := os.Stat(main); e != nil || info.Mode().Perm() != 0640 {
				t.Fatal("nginx.conf permissions changed")
			}
			if scenario != "stock" && scenario != "http2" {
				if err == nil || read(main) != before || strings.Contains(string(result), "AXO_CDN_OK") {
					t.Fatalf("unexpected success or failed rollback: %s", result)
				}
				if _, e := os.Lstat(vhost); !os.IsNotExist(e) {
					t.Fatal("failed publication left a vhost")
				}
				if strings.Contains(string(result), "AXO_CDN_LOG_CONFIG") != (scenario == "custom") {
					t.Fatalf("unexpected failure: %s", result)
				}
				if scenario != "custom" && read(filepath.Join(dir, "failed")) != scenario+"\n" {
					t.Fatal("wrong rollback stage")
				}
				return
			}
			if err != nil || string(result) != "AXO_CDN_OK\n" {
				t.Fatalf("publish: %v %s", err, result)
			}
			config := read(main)
			if !strings.Contains(config, "map $server_name $axottle_cdn_loggable {") ||
				!strings.Contains(config, "default 1;") || !strings.Contains(config, y.Origin+" 0;") ||
				!strings.Contains(config, "access_log /var/log/nginx/access.log combined if=$axottle_cdn_loggable;") ||
				strings.Count(config, "access_log ") != 1 || !strings.Contains(config, "error_log /var/log/nginx/error.log;") {
				t.Fatal(config)
			}
			if _, ok := cdnsite.Rewrite(read(vhost), y, "", "/srv/site/current"); !ok {
				t.Fatal("agent rejected the installer output")
			}
		})
	}
}

func cdnPackageDigest(t *testing.T, data string) string {
	t.Helper()
	cmd := exec.Command("md5sum")
	cmd.Stdin = strings.NewReader(data)
	b, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(b))[0]
}
