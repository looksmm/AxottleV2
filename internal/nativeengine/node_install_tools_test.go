package nativeengine

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the actual Bash program with an isolated PATH. The test cannot
// invoke a system package manager, including when run as root in CI.
func TestNodeToolPackages(t *testing.T) {
	for _, tc := range []struct {
		name, manager, missing string
		code                   int
	}{
		{"complete", "apt-get", "", 0},
		{"minimal", "apt-get", "python3 sha256sum flock systemctl", 0},
		{"locked", "apt-get", "curl", 0},
		{"rpm", "dnf", "tar openssl", 0},
		{"unsupported", "", "curl", 62},
		{"index", "apt-get", "python3", 60},
		{"install", "apt-get", "openssl", 61},
		{"partial", "apt-get", "curl python3", 63},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := t.TempDir()
			write := func(name, script string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/bash\n"+script), 0700); err != nil {
					t.Fatal(err)
				}
			}
			write("id", "echo 0")
			write("sleep", "exit 0")
			for _, tool := range strings.Fields("tar curl python3 openssl sha256sum flock systemctl") {
				if !strings.Contains(" "+tc.missing+" ", " "+tool+" ") {
					write(tool, "exit 0")
				}
			}
			if tc.manager != "" {
				write(tc.manager, `
echo "$*" >> "$PATH/log"
case " $* " in
  *" update "*)
    [[ $MODE != index ]] || exit 1
    if [[ $MODE == locked && ! -f $PATH/lock ]]; then > "$PATH/lock"; exit 1; fi
    exit 0 ;;
esac
[[ $MODE != install ]] || exit 1
for pkg in "$@"; do
    case "$pkg" in
      coreutils) tool=sha256sum ;;
      util-linux) tool=flock ;;
      systemd) tool=systemctl ;;
      curl|tar|python3|openssl) tool=$pkg ;;
      *) continue ;;
    esac
    [[ $MODE != partial || $tool != python3 ]] || continue
    /bin/ln -s "$PATH/id" "$PATH/$tool" || exit 5
done
`)
			}
			// The test host need not run systemd or ship Debian's CA file.
			script := strings.NewReplacer("/run/systemd/system", bin, "/etc/debian_version", bin+"/no-debian").Replace(sshTools)
			cmd := exec.Command("/bin/bash", "-c", script)
			cmd.Env = []string{"PATH=" + bin, "MODE=" + tc.name}
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if (tc.code == 0 && err != nil) || (tc.code != 0 && (!errors.As(err, &exit) || exit.ExitCode() != tc.code)) {
				t.Fatalf("unexpected result %v %s", err, out)
			}
			raw, _ := os.ReadFile(filepath.Join(bin, "log"))
			log := string(raw)
			if tc.missing == "" && log != "" {
				t.Fatal("package manager ran on a prepared node", log)
			}
			if tc.name == "minimal" && !strings.HasSuffix(log, "--no-upgrade python3 coreutils util-linux systemd\n") {
				t.Fatal("incorrect package selection", log)
			}
			if tc.name == "locked" && strings.Count(log, " update\n") != 2 {
				t.Fatal("missing retry", log)
			}
			if tc.code != 0 {
				msg := toolSetupError(tc.code, out).Error()
				want := tc.missing
				if tc.name == "partial" {
					want = "python3"
				}
				if !strings.Contains(msg, want) || tc.name == "partial" && strings.Contains(msg, "curl") {
					t.Fatal(msg)
				}
			}
		})
	}
}
