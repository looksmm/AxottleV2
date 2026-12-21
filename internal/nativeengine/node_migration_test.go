package nativeengine

import (
	"os/exec"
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
