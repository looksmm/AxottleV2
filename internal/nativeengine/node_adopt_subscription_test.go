package nativeengine

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Keep the real program, file permissions, lock and archive verification.
// Substitute only the machine's root, system commands and local status probe.
const adoptHostFixture = `
mode = os.environ["FIXTURE"]

def command(args, **kw):
    if args[:4] == ("systemctl", "show", "-p", "LoadState"):
        if mode == "registered":
            value = "loaded"
        else:
            return subprocess.CompletedProcess(args, 4, stdout=b"not-found\n")
    elif args[:4] == ("systemctl", "show", "-p", "DropInPaths"):
        value = "/etc/custom.conf" if mode == "drop-in" else ""
    elif args[:3] == ("docker", "context", "inspect"):
        value = "unix:///var/run/docker.sock" if mode != "context" else "tcp://different"
    elif args[:3] == ("docker", "compose", "version"):
        value = "2.40.3+ds1-0ubuntu1"
    elif args[:3] == ("docker", "ps", "-a"):
        value = ("remnawave-subscription-page running axottle-subscription page\n"
                 "axottle-subscription-caddy-1 running axottle-subscription caddy")
        if mode == "extra-service":
            value += "\nextra running other service"
    elif args[:3] == ("docker", "volume", "ls"):
        value = "axottle-subscription_config\naxottle-subscription_data"
        if mode == "extra-volume":
            value += "\nextra"
    else:
        raise AssertionError("unapproved command")
    return subprocess.CompletedProcess(args, 0, stdout=value.encode())

def controller(path):
    assert Path(path) == CONTROL
    def target(cfg, op):
        assert cfg["Target"] == "11.22.33.44" and cfg["Role"] == "target" and op == "check"
        return dict(Installed=True, HTTPS=mode != "https", Days=31,
                    Synced=mode != "sync", Pages=0 if mode == "empty" else 4)
    return {"target": target}

subprocess.run = command
runpy.run_path = controller
if mode == "busy":
    second = LOCK.open("rb")
    fcntl.flock(second, fcntl.LOCK_EX | fcntl.LOCK_NB)
`

func TestAdoptSubscription(t *testing.T) {
	raw, err := os.ReadFile("node_adopt_subscription.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(raw)
	pkg := filepath.Join("..", "..", "packaging", "subscription-pages")
	assets := map[string]string{}
	for _, file := range strings.Fields("compose.yml control.py Caddyfile refresh.py axottle-page-refresh.service axottle-page-refresh.timer snapshot.cjs") {
		data, err := os.ReadFile(filepath.Join(pkg, file))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(script, fmt.Sprintf(`"%s": "%x"`, file, sha256.Sum256(data))) {
			t.Fatal("review installed SUB compatibility before updating digest:", file)
		}
		assets[file] = string(data)
	}
	const input = "sub.example.org\n11.22.33.44\n11.22.33.45\n"
	const role = "opt/axottle-subscription/"
	const inventory = "etc/axottle-subscription.json"
	const ctl = "usr/local/lib/axottle-subscription.py"
	const lib = "usr/local/lib/axottle-page-refresh/"
	const units = "etc/systemd/system/"
	const lock = "run/axottle-subscription.lock"
	const backups = "var/backups"
	for _, tc := range []struct {
		name string
		code int
	}{
		{"check", 0}, {"backup", 0}, {"empty-prefix", 0}, {"legacy-probe", 0}, {"wrong-probe", 91},
		{"unknown-phase", 90}, {"truncated", 90}, {"wrong-target", 91}, {"duplicate", 91}, {"bad-json", 91},
		{"link", 92}, {"loose-env", 92}, {"hardlink", 92}, {"unsafe-parent", 92},
		{"previous-scripts", 0}, {"controller", 93}, {"refresh", 93}, {"snapshot", 93}, {"override", 94}, {"bootstrap", 94},
		{"registered", 94}, {"drop-in", 94}, {"context", 95}, {"extra-service", 95}, {"extra-volume", 95},
		{"busy", 96}, {"https", 97}, {"sync", 97}, {"empty", 97}, {"cannot-backup", 98},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			local := func(name string) string { return filepath.Join(base, name) }
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			write := func(name, content string, mode os.FileMode) {
				t.Helper()
				p := local(name)
				must(os.MkdirAll(filepath.Dir(p), 0700))
				must(os.WriteFile(p, []byte(content), mode))
				must(os.Chmod(p, mode))
			}
			phase, prefix := "backup", "sub"
			if tc.name == "check" {
				phase = "check"
			}
			if tc.name == "empty-prefix" {
				prefix = ""
			}
			must(os.MkdirAll(local(backups), 0700))
			must(os.MkdirAll(local(role+"horizon"), 0700))
			write(lock, "", 0600)
			write(role+".env", "SUB_DOMAIN=sub.example.org\n", 0600)
			write(role+"page.env", "fixture-only\n", 0600)
			cfg := fmt.Sprintf(`{"Role":"target","Target":"11.22.33.44","Origin":"11.22.33.45","Domain":"sub.example.org","Prefix":%q,"Probe":"/_axottle_probe_204"}`, prefix)
			if tc.name == "legacy-probe" {
				cfg = strings.Replace(cfg, "/_axottle_probe_204", "/_custom_probe_204", 1)
			} else if tc.name == "wrong-probe" {
				cfg = strings.Replace(cfg, "/_axottle_probe_204", "/sub", 1)
			}
			write(inventory, cfg, 0600)
			write(ctl, assets["control.py"], 0755)
			for name, data := range assets {
				write(role+name, data, 0644)
				switch name {
				case "snapshot.cjs", "refresh.py":
					write(lib+name, data, 0644)
				case "axottle-page-refresh.timer", "axottle-page-refresh.service":
					write(units+name, data, 0644)
				}
			}
			stdin := phase + "\n" + input + prefix + "\n"
			switch tc.name {
			case "unknown-phase":
				stdin = "install\n" + input + "sub\n"
			case "truncated":
				stdin = "backup\n" + input + "sub"
			case "wrong-target":
				stdin = strings.Replace(stdin, "11.22.33.44", "11.22.33.46", 1)
			case "bad-json":
				write(inventory, "{", 0600)
			case "duplicate":
				write(inventory, `{"Role":"origin",`+cfg[1:], 0600)
			case "link":
				must(os.Rename(local(ctl), local("elsewhere")))
				must(os.Symlink(local("elsewhere"), local(ctl)))
			case "loose-env":
				must(os.Chmod(local(role+"page.env"), 0644))
			case "hardlink":
				must(os.Link(local(inventory), local("linked")))
			case "unsafe-parent":
				must(os.Chmod(local("opt"), 0777))
			case "previous-scripts":
				// Reconstruct the two original 1.24.0 scripts and exercise the real digest checks.
				oldControl := strings.Replace(assets["control.py"], `if not state.get("Running"):
            return dict(result, Problem="page_stopped")
        if (state.get("Health") or {}).get("Status") != "healthy":
            return dict(result, Problem="page_unhealthy")`, `require(state["Running"] and state["Health"]["Status"] == "healthy")`, 1)
				oldRefresh := strings.Replace(assets["refresh.py"], `if (attempt.exists() and attempt.read_text().strip() == desired
            and 0 <= time.time() - attempt.stat().st_mtime < 300):`, `if attempt.exists() and 0 <= time.time() - attempt.stat().st_mtime < 300:`, 1)
				if oldControl == assets["control.py"] || oldRefresh == assets["refresh.py"] {
					t.Fatal("missing legacy fixture")
				}
				write(ctl, oldControl, 0755)
				write(lib+"refresh.py", oldRefresh, 0644)
			case "refresh":
				write(lib+"refresh.py", "modified", 0644)
			case "controller":
				write(ctl, "modified", 0755)
			case "snapshot":
				write(role+"snapshot.cjs", "modified", 0644)
			case "override":
				write(role+"docker-compose.override.yml", "", 0644)
			case "bootstrap":
				write(units+"axottle-subscription-bootstrap.service", "present", 0644)
			case "cannot-backup":
				must(os.Remove(local(backups)))
			}
			program := strings.Replace(script, `BASE = Path("/")`, fmt.Sprintf("BASE = Path(%q)", base), 1)
			program = strings.Replace(program, "os.umask(0o077)", adoptHostFixture+"\nos.umask(0o077)", 1)
			if !strings.Contains(program, base) || !strings.Contains(program, adoptHostFixture) {
				t.Fatal("test machine substitution failed")
			}
			cmd := exec.Command("/bin/bash", "-eu", "-c", program+"\necho amd64\n")
			cmd.Env = []string{"FIXTURE=" + tc.name}
			cmd.Stdin = strings.NewReader(stdin)
			out, err := cmd.CombinedOutput()
			var fail *exec.ExitError
			if tc.code == 0 && (err != nil || string(out) != "amd64\n") ||
				tc.code != 0 && (!errors.As(err, &fail) || fail.ExitCode() != tc.code || len(out) > 0) {
				t.Fatalf("want exit %d, got %v, output %q", tc.code, err, out)
			}
			archives, err := filepath.Glob(local(backups + "/*"))
			must(err)
			if tc.code != 0 || phase != "backup" {
				if len(archives) > 0 {
					t.Fatal("unexpected file created", archives)
				}
				return
			}
			if len(archives) != 1 {
				t.Fatal("expected one backup", archives)
			}
			checkAdoptionArchive(t, base, archives[0])
		})
	}
}

func checkAdoptionArchive(t *testing.T, base, name string) {
	t.Helper()
	info, err := os.Stat(name)
	if err != nil || info.Mode() != 0600 {
		t.Fatal("expected private archive", err)
	}
	file, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	archive := tar.NewReader(gz)
	entries := map[string]bool{}
	for {
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil || !filepath.IsLocal(header.Name) || header.Typeflag != tar.TypeReg || entries[header.Name] {
			t.Fatal("unrecognized archive entry", err)
		}
		entries[header.Name] = true
		want, err := os.ReadFile(filepath.Join(base, header.Name))
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(archive)
		if err != nil || string(got) != string(want) {
			t.Fatal("backup differs", header.Name)
		}
	}
	if len(entries) != 15 || !entries["opt/axottle-subscription/page.env"] || !entries["etc/axottle-subscription.json"] {
		t.Fatal("wrong archive contents", entries)
	}
}
