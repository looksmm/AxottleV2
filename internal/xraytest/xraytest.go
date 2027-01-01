// Package xraytest runs isolated synthetic configurations in integration tests.
// No production configuration, environment, user account or geo assets are used.
package xraytest

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func Binary(t testing.TB) string {
	t.Helper()
	path := os.Getenv("XRAY_BIN")
	if path == "" {
		var err error
		path, err = exec.LookPath("xray")
		if err != nil {
			t.Skip("set XRAY_BIN to run the local Xray integration")
		}
	}
	path, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func Command(ctx context.Context, bin, work string, body []byte, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, append([]string{"run", "-format", "json", "-config", "stdin:"}, args...)...)
	cmd.Env = []string{"GOMAXPROCS=2", "XRAY_LOCATION_ASSET=" + work}
	cmd.Dir = work
	cmd.Stdin = bytes.NewReader(body)
	return cmd
}

// Check is restricted to tests using synthetic data. Never print output
// from an Xray process that has handled a user's subscription.
func Check(t testing.TB, raw []byte) {
	t.Helper()
	bin := Binary(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	cmd := Command(ctx, bin, t.TempDir(), raw, "-test")
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("xray run -test: %v\n%.1024s", err, log)
	}
}
