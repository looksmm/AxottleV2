package nativeengine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrationCommand(t *testing.T) {
	s := nodeInstaller{origin: "https://panel.example.test", agentBuild: "230", agentRevision: strings.Repeat("a", 40)}
	from, to := "looksmm-391911a7c1b0", "looksmm-aaaaaaaaaaaa"
	cmd := s.migrationCommand("node1", "ag_test1", from, to)
	if !strings.Contains(cmd, "sha256sum -c") || !strings.Contains(cmd, "--update flow-230") || strings.Contains(cmd, "AXE_TOKEN") {
		t.Fatal("missing node-specific update")
	}
	if e := exec.Command("bash", "-n", "-c", cmd).Run(); e != nil {
		t.Fatal(e)
	}
	for _, args := range [][4]string{{"node1", "ag_test1", to, to}, {"n'", "a", from, to}, {"n", "ag_1;echo", from, to}, {"n", "ag_1", from, from}} {
		if s.migrationCommand(args[0], args[1], args[2], args[3]) != "" {
			t.Fatal("unexpected command")
		}
	}
	s.origin = "https://invalid/path"
	if s.migrationCommand("node1", "ag_test1", from, to) != "" {
		t.Fatal("invalid origin")
	}
}

func TestMigrationCommandOnPanel(t *testing.T) {
	s := nodeInstaller{origin: "https://panel.example.test", agentBuild: "230", agentRevision: strings.Repeat("a", 40)}
	cmd := s.migrationCommand("node1", "ag_test1", "looksmm-391911a7c1b0", "looksmm-aaaaaaaaaaaa")
	for _, tc := range []struct{ name, service, want string }{
		{"panel", "true", "сервер панели"},
		{"empty server", "false", "Сверьте адрес"},
		{"lost registration", "true", "Не перезапускайте"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.name == "lost registration" {
				if err := os.Mkdir(filepath.Join(dir, "axottle-agent"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "axottle-agent/source-policy.json"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			script := strings.NewReplacer("/var/lib/", dir+"/", "/etc/", dir+"/").Replace(cmd)
			stubs := "id(){ echo 0; }; systemctl(){ " + tc.service + "; }; mktemp(){ exit 77; }; curl(){ exit 78; }; "
			out, err := exec.Command("sh", "-c", stubs+script).CombinedOutput()
			if err == nil || !strings.Contains(string(out), tc.want) || strings.Contains(string(out), "Traceback") {
				t.Fatalf("expected refusal before download, got %v %s", err, out)
			}
		})
	}
}
