package paneltraffic

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackupStatus(t *testing.T) {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC).Unix()
	const body = `{"backup_at":"2026-01-01T12:00:00Z","restore_at":"2026-01-01T13:00:00Z","restore_ok":true,"offsite":true,"encrypted":true,"interval_hours":24,"duration_seconds":12}`
	path := filepath.Join(t.TempDir(), "backup.json")
	if got := readBackupStatus(path, now); got.State != "missing" {
		t.Fatal(got)
	}
	for _, test := range []struct {
		name, raw, want string
		advance         int64
	}{
		{"exact deadline", body, "fresh", 0},
		{"overdue", body, "stale", 1},
		{"empty", "\n ", "empty", 0},
		{"not run", strings.ReplaceAll(strings.ReplaceAll(body, `"2026-01-01T13:00:00Z"`, "null"), "restore_ok\":true", "restore_ok\":false"), "fresh", 0},
		{"failed", strings.Replace(body, "true", "false", 1), "fresh", 0},
		{"incomplete", `{"backup_at":"2026-01-01T12:00:00Z"}`, "invalid", 0},
		{"invalid restore", strings.Replace(body, "13:00:00Z", "91:00:00Z", 1), "invalid", 0},
		{"future", strings.Replace(body, "2026", "2028", 1), "invalid", 0},
		{"non UTC", strings.Replace(body, "Z", "+03:00", 1), "invalid", 0},
		{"interval", strings.Replace(body, ":24", ":0", 1), "invalid", 0},
		{"negative duration", strings.Replace(body, ":12}", ":-1}", 1), "invalid", 0},
		{"trailing", body + body, "invalid", 0},
		{"untrusted fields", strings.Replace(body, "}", `,"location":"private-name"}`, 1), "invalid", 0},
		{"oversized", body + strings.Repeat(" ", 4096), "invalid", 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(test.raw), 0600); err != nil {
				t.Fatal(err)
			}
			got := readBackupStatus(path, now+test.advance)
			raw, err := json.Marshal(got)
			if err != nil || got.State != test.want || got.Checked != now+test.advance || strings.Contains(string(raw), "private-name") {
				t.Fatal(string(raw), err)
			}
			if test.want == "fresh" || test.want == "stale" {
				if got.backupReceipt == nil || *got.Duration != 12 || got.Interval != 24 || !strings.Contains(string(raw), "backup_at") {
					t.Fatal(string(raw))
				}
				if test.name == "failed" && *got.RestoreOK || test.name == "not run" && got.RestoreOK != nil {
					t.Fatal(string(raw))
				}
			} else if got.backupReceipt != nil {
				t.Fatal("partial receipt leaked")
			}
		})
	}
	if err := os.Symlink(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	for _, blocked := range []string{path + ".link", filepath.Dir(path)} {
		if got := readBackupStatus(blocked, now); got.State != "unavailable" {
			t.Fatal(got)
		}
	}
}
func TestBackupOwnerOverview(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "status")
	if err := os.WriteFile(path, []byte(`{"backup_at":"2024-01-01T00:00:00Z","offsite":false,"encrypted":false,"interval_hours":24,"duration_seconds":0}`), 0600); err != nil {
		t.Fatal(err)
	}
	c := &Center{guardPath: filepath.Join(dir, "guard"), backupPath: path}
	w := httptest.NewRecorder()
	c.ServeHTTP(w, httptest.NewRequest("GET", SecurityPath+"?path=ignored", nil))
	b := w.Body.String()
	if w.Code != 200 || !strings.Contains(b, `"backup":{"state":"stale"`) || !strings.Contains(b, `"offsite":false`) || strings.Contains(b, dir) {
		t.Fatal(b)
	}
}
