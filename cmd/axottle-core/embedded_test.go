package main

import (
	"os"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/version"
)

func TestEmbeddedIgnoresLegacyEngineAndRequiresDSN(t *testing.T) {
	saved, args := version.EngineRequired, os.Args
	defer func() { version.EngineRequired, os.Args = saved, args }()
	version.EngineRequired = "embedded"
	os.Args = []string{"axottle", "serve"}
	t.Setenv("AXOTTLE_ENGINE_SOCKET", "/tmp/not-an-engine.sock")
	t.Setenv("AXOTTLE_ENGINE_PATH", "/tmp/not-an-engine")
	t.Setenv("AXOTTLE_DB_URL", "")
	if path, err := enginePath(); err != nil || path != "" {
		t.Fatal("embedded distribution delegated to external process")
	}
	if err := run(); err == nil || !strings.Contains(err.Error(), "AXOTTLE_DB_URL") {
		t.Fatalf("missing deployment DSN should stop before initialization: %v", err)
	}
}
