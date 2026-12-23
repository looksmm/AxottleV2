package core_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestCoreRepositoryHygiene guards against regression of previously duplicated
// upstream SQL schemas and stale open-core export manifests.
func TestCoreRepositoryHygiene(t *testing.T) {
	root := filepath.Join("..", "..")
	removed := []string{
		"export-manifest.json",
		".axottle-core-mirror.json",
	}
	for _, rel := range removed {
		if _, err := os.Lstat(filepath.Join(root, rel)); err == nil {
			t.Errorf("obsolete export metadata %q reappeared", rel)
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	matches, err := filepath.Glob(filepath.Join(root, "internal", "coredata", "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Errorf("shared migrations belong in AxottleV2-engine/runtime/coredata: %v", matches)
	}
}

// package_agent.py builds the Linux agent with Core's selected versions.
// Those can differ from the versions tested by the standalone Agent module.
func TestPackagedAgentDependencies(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "go", "list", "-mod=readonly", "-deps",
				"github.com/looksmm/AxottleV2-agent/cmd/axottle-agent")
			cmd.Env = append(os.Environ(), "GOWORK=off", "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("go list: %v\n%s", err, out)
			}
			for _, dep := range strings.Fields(string(out)) {
				for _, root := range []string{"database/sql", "github.com/jackc/pgx",
					"github.com/looksmm/AxottleV2", "github.com/looksmm/AxottleV2-engine", "github.com/looksmm/AxottleV2-web"} {
					if dep == root || strings.HasPrefix(dep, root+"/") {
						t.Errorf("packaged agent pulls in %s", dep)
					}
				}
			}
		})
	}
}
