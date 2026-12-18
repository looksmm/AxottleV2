package nativeengine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestInspectorSchedule(t *testing.T) {
	db, run := abuseTestDB(t)
	for _, table := range []string{"remnawave_connections", "core_rw_schedule", "remnawave_user_sync", "remnawave_users_snapshot"} {
		run("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			w.WriteHeader(401)
			return
		}
		total := 1
		switch calls.Add(1) {
		case 2:
			total = 2
		case 3, 4:
			w.WriteHeader(403)
			return
		}
		fmt.Fprintf(w, `{"response":{"total":%d,"users":[{"uuid":"u","username":"fixture","status":"ACTIVE","subscriptionUuid":"never"}]}}`, total)
	}))
	defer srv.Close()
	run("INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted) VALUES ('cx','p','test','" + srv.URL + "','test')")
	a := NewAPIPlane(db, nil)
	ctx := t.Context()
	if _, err := a.inspection(ctx, "cx", "other"); err == nil {
		t.Fatal("cross-project access")
	}
	v, err := a.inspection(ctx, "cx", "p")
	if err != nil || v.Enabled || v.Hours != 24 {
		t.Fatal(v, err)
	}
	in := inspectRequest{Action: "schedule", Revision: v.Revision, Hours: 7, Interval: 2, Enabled: true, Partial: true}
	if _, err = a.claimInspection(ctx, "cx", "p", in); err != nil {
		t.Fatal(err)
	}
	if _, err = a.claimInspection(ctx, "cx", "p", in); err == nil {
		t.Fatal("replay")
	}
	a = NewAPIPlane(db, nil)
	t.Run("concurrent", func(t *testing.T) {
		for range 3 {
			t.Run("worker", func(t *testing.T) { t.Parallel(); a.dueAccounts(ctx) })
		}
	})
	v, err = a.inspection(ctx, "cx", "p")
	if err != nil || v.Busy || v.Next == nil || v.Synced == nil || v.Outcome != "done" || calls.Load() != 1 {
		t.Fatal(v, err, calls.Load())
	}
	for range 2 {
		run("UPDATE core_rw_schedule SET next_at=now()")
		a.dueAccounts(ctx)
		v, err = a.inspection(ctx, "cx", "p")
		if err != nil || v.Busy || !v.Problem || v.Outcome != "failed" {
			t.Fatal(v, err)
		}
		var kept bool
		if err = db.QueryRow("SELECT count(*)=1 FROM remnawave_users_snapshot WHERE username='fixture' AND raw_json='{}'").Scan(&kept); err != nil || !kept {
			t.Fatal(err, "lost snapshot")
		}
	}
	in.Revision = v.Revision
	in.Enabled = false
	if _, err = a.claimInspection(ctx, "cx", "p", in); err != nil {
		t.Fatal(err)
	}
	v, err = a.inspection(ctx, "cx", "p")
	if err != nil || v.Enabled || v.Next != nil {
		t.Fatal(v, err)
	}
}

func TestInspectorComposition(t *testing.T) {
	if os.Getenv("AXOTTLE_TEST_COMPOSE") == "" {
		t.Skip("requires disposable inspector Compose fixture")
	}
	h := inspectorHost{Compose: os.Getenv("AXOTTLE_TEST_COMPOSE"), Service: "inspector"}
	ctx := t.Context()
	if !h.composeReady() || h.state(ctx) != "running" {
		t.Fatal("compose unavailable")
	}
	if err := h.apply(ctx, "shell"); err == nil {
		t.Fatal("unknown operation")
	}
	for _, op := range []string{"restart", "stop", "start"} {
		if err := h.apply(ctx, op); err != nil {
			t.Fatal(op, err)
		}
	}
	logs, err := h.log(ctx)
	if err != nil || !strings.Contains(strings.Join(logs, " "), "INFO") || strings.Contains(strings.Join(logs, " "), "token") {
		t.Fatal(err, "log redaction")
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if h.state(cancelled) != "unknown" {
		t.Fatal("missing timeout")
	}
	h.Service = "not-here"
	if err = h.apply(ctx, "stop"); err == nil {
		t.Fatal("missing target")
	}
}

func TestInspectorArchive(t *testing.T) {
	if os.Getenv("AXOTTLE_TEST_PG_ISOLATED") != "1" {
		t.Skip("requires disposable PG service file")
	}
	dir := t.TempDir()
	h := inspectorHost{Source: "inspector_source", Target: "inspector_target", Key: filepath.Join(dir, "key"), Directory: dir}
	if err := os.WriteFile(h.Key, []byte(randomHex(32)), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	name, err := h.dump(ctx)
	if err != nil {
		t.Fatal(err)
	}
	db, err := h.restore(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	defer exec.Command("dropdb", "-w", "--maintenance-db=service="+h.Target, db).Run()
	body, err := exec.Command("psql", "-X", "-At", "--dbname=service="+h.Target+" dbname="+db, "-c", "select sum(c) from sample").Output()
	if err != nil || strings.TrimSpace(string(body)) != "71" {
		t.Fatal(err, "invalid restore")
	}
	if err = os.Truncate(filepath.Join(dir, name), 90); err != nil {
		t.Fatal(err)
	}
	if _, err = h.restore(ctx, name); err == nil {
		t.Fatal("corrupt backup accepted")
	}
	if _, err = h.restore(ctx, "../key"); err == nil {
		t.Fatal("arbitrary file")
	}
}
