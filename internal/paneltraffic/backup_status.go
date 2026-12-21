package paneltraffic

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"syscall"
	"time"
)

// Read only a small receipt written by the backup job. Never return file
// paths, job output, locations, credentials or command arguments to the UI.
const backupStatusFile = "/var/lib/axottlev2/backup-status.json"

type backupReceipt struct {
	BackupAt  string  `json:"backup_at"`
	RestoreAt string  `json:"restore_at,omitempty"`
	RestoreOK *bool   `json:"restore_ok,omitempty"`
	Offsite   *bool   `json:"offsite"`
	Encrypted *bool   `json:"encrypted"`
	Interval  uint32  `json:"interval_hours"`
	Duration  *uint32 `json:"duration_seconds"`
}
type backupStatus struct {
	State   string `json:"state"`
	Checked int64  `json:"checked_at"`
	*backupReceipt
}

func backupTime(value string, now int64) (int64, bool) {
	at, err := time.Parse(time.RFC3339, value)
	_, offset := at.Zone()
	return at.Unix(), err == nil && offset == 0 && at.Unix() > 0 && at.Unix() <= now
}
func readBackupStatus(path string, now int64) backupStatus {
	result := backupStatus{State: "unavailable", Checked: now}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		result.State = "missing"
		return result
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return result
	}
	// Avoid following a substituted symlink or blocking on a FIFO during rotation.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return result
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() || opened.Mode().Perm()&0022 != 0 {
		return result
	}
	const limit = 4096
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return result
	}
	result.State = "invalid"
	if len(data) > limit {
		return result
	}
	if len(bytes.TrimSpace(data)) == 0 {
		result.State = "empty"
		return result
	}
	var r backupReceipt
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&r) != nil || decoder.Decode(&struct{}{}) != io.EOF || r.Interval == 0 || r.Duration == nil || r.Encrypted == nil || r.Offsite == nil {
		return result
	}
	backup, ok := backupTime(r.BackupAt, now)
	if !ok {
		return result
	}
	if r.RestoreAt != "" {
		if _, ok := backupTime(r.RestoreAt, now); !ok || r.RestoreOK == nil {
			return result
		}
	} else if r.RestoreOK != nil {
		if *r.RestoreOK {
			return result
		}
		r.RestoreOK = nil
	}
	result.backupReceipt = &r
	result.State = "fresh"
	if now-backup > int64(r.Interval)*3600 {
		result.State = "stale"
	}
	return result
}
