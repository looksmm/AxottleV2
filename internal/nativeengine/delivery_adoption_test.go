package nativeengine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2/internal/subpage"
)

func TestDeliveryAdoptionPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("node_install_recipes node_install_steps node_domains node_current_status remnawave_connections agent_enrollment_tokens admins admin_projects admin_totp sessions franchise_claims") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(fmt.Sprintf(`INSERT INTO admins(id,username,permissions,is_bootstrap_superuser) VALUES ('me','owner','["*"]',true);
 INSERT INTO sessions(id,admin_id,token_hash,expires_at) VALUES('s1','me','%x',now()+interval '1 hour');
 INSERT INTO admin_projects(admin_id,project_id) VALUES('me','p');
 INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted) VALUES ('rw','p','Live','https://panel.example.org/api/','other')`, sha256.Sum256([]byte("owner"))))
	agent := NewAgentPlane(db, nil)
	agent.RegisterNative = func(string, string, string, string, string) error { return nil }
	api := NewAPIPlane(db, agent)
	api.StartNodeInstalls(t.Context(), "https://panel.example.org", "146", strings.Repeat("a", 40))
	s := api.install
	s.bundle = func(context.Context, string) (io.Reader, error) {
		return strings.NewReader("pinned-script\nraw-bundle"), nil
	}
	var calls, checks atomic.Int32
	var failBackup atomic.Bool
	script := make(chan string, 1)
	pin := setupTestSSH(t, s, script, &calls, &failBackup)
	cfg := subpage.Server{Project: "p", Connection: "rw", Domain: "sub.example.org", Target: "1.2.3.4", Origin: "11.22.33.45", Prefix: "sub", OriginKey: "SHA256:" + strings.Repeat("a", 43), Identity: "/test/private-key", TargetKey: pin}
	path := t.TempDir() + "/inventory"
	raw, _ := json.Marshal(cfg)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXOTTLE_SUBSCRIPTION_SERVER", path)
	cfgp, err := effectiveServer(t.Context(), db, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	report := subpage.Report{Domain: cfg.Domain, Origin: cfg.Origin, Target: cfg.Target, Current: cfg.Target, Prefix: cfg.Prefix, Healthy: true, Ready: true, OriginReady: true, Installed: true, HTTPS: true, Synced: true, CheckedUntil: time.Now().Unix() + 90}
	s.adoptionCheck = func(ctx context.Context, c subpage.Server) (subpage.Report, error) {
		if checks.Add(1) == 3 {
			return subpage.Report{}, subpage.ErrRemote
		}
		return report, nil
	}
	view := func() adoptionStatus { return api.adoptionView(t.Context(), cfgp, report) }
	ready := view()
	if ready.State != "ready" || len(ready.Revision) != 64 || ready.Name != "SUB-1" {
		t.Fatal(ready)
	}
	stale := report
	stale.CheckedUntil = time.Now().Unix() - 1
	if st := api.adoptionView(t.Context(), cfgp, stale); st.Revision != "" || st.State != "unavailable" {
		t.Fatal(st)
	}
	const url = "/api/v1/subscription-page/server?connection_id=rw&view=adopt"
	var auth string
	call := func(path string, data any, want int) map[string]any {
		t.Helper()
		wire, _ := json.Marshal(data)
		req := httptest.NewRequest("POST", path, bytes.NewReader(wire))
		w := httptest.NewRecorder()
		if strings.HasPrefix(path, "/agent") {
			req.Header.Set("Authorization", "Bearer "+auth)
			if !agent.Handle(w, req) {
				t.Fatal(path)
			}
		} else {
			req.Header.Set(nativeSessionHeader, "owner")
			req.Header.Set("X-Axottle-Project", "p")
			if !api.Handle(w, req) {
				t.Fatal(path)
			}
		}
		if w.Code != want || strings.Contains(w.Body.String(), "sample-pass") {
			t.Fatalf("%s %d expected %d: %.200s", path, w.Code, want, w.Body.String())
		}
		var doc map[string]any
		if json.Unmarshal(w.Body.Bytes(), &doc) != nil {
			t.Fatal(path)
		}
		return doc
	}
	q := map[string]string{"name": ready.Name, "revision": ready.Revision, "ssh_user": "root", "ssh_auth_mode": "password", "ssh_password": "sample-pass"}
	q["ip"] = "11.22.33.44"
	call(url, q, 400)
	delete(q, "ip")
	exec("UPDATE admins SET is_bootstrap_superuser=false")
	call(url, q, 403)
	exec("UPDATE admins SET is_bootstrap_superuser=true")
	exec("INSERT INTO franchise_claims(resource,service) VALUES ('host:sub.example.org','partner')")
	call(url, q, 409)
	exec("DELETE FROM franchise_claims")
	if calls.Load() != 0 {
		t.Fatal("unexpected SSH before validation")
	}
	start := func() string {
		t.Helper()
		r := call(url, q, 202)
		for i := 0; r["status"] == "connecting" && i < 200; i++ {
			time.Sleep(15 * time.Millisecond)
			r = call("/api/v1/nodes/install/start-status", map[string]any{"ticket": r["ticket"]}, 202)
		}
		if r["id"] == nil || r["status"] != "running" {
			t.Fatal("no node reserved")
		}
		return r["id"].(string)
	}
	wait := func(state string) adoptionStatus {
		t.Helper()
		for i := 0; i < 200; i++ {
			if st := view(); st.State == state {
				return st
			}
			time.Sleep(20 * time.Millisecond)
		}
		var status, msg string
		db.QueryRow("SELECT status,coalesce(error,'') FROM node_install_recipes ORDER BY created_at DESC LIMIT 1").Scan(&status, &msg)
		t.Fatal(state, view(), status, msg)
		return adoptionStatus{}
	}
	failBackup.Store(true)
	id := start()
	failed := wait("failed")
	if failed.Node != id || failed.Revision == ready.Revision || len(script) != 0 {
		t.Fatal("failed backup initiated installation")
	}
	call(url, q, 409)
	q["revision"] = failed.Revision
	if start() != id {
		t.Fatal("retry created another node")
	}
	select {
	case wire := <-script:
		parts := strings.SplitN(wire, "\n", 4)
		if len(parts) != 4 || parts[1] != id || parts[3] != "pinned-script\nraw-bundle" {
			t.Fatal("wrong role")
		}
		registered := call("/agent/v1/enroll", map[string]any{"enrollment_token": parts[2], "agent_version": "looksmm-aaaaaaaaaaaa"}, 200)
		auth = registered["auth_token"].(string)
	case <-time.After(5 * time.Second):
		t.Fatal("no installer")
	}
	call("/agent/v1/heartbeat", map[string]any{"version": "test", "capabilities": map[string]bool{"subscription_delivery": true}}, 200)
	linked := wait("linked")
	if !linked.Online || linked.Node != id || linked.Revision != "" || checks.Load() != 4 {
		t.Fatal(linked, checks.Load())
	}
	call(url, q, 409)
	exec("UPDATE node_install_recipes SET status='failed' WHERE status='success'")
	if st := view(); st.State != "incomplete" || st.Revision != "" || st.VerifyRevision != "" {
		t.Fatal(st)
	}

	exec("UPDATE node_install_steps SET status='failed',error='busy' WHERE type='subscription.verify' AND status='success'")
	retry := view()
	if retry.State != "incomplete" || len(retry.VerifyRevision) != 64 || retry.Revision != "" {
		t.Fatal(retry)
	}
	const verify = "/api/v1/subscription-page/server?connection_id=rw&view=verify"
	b := map[string]string{"revision": retry.VerifyRevision}
	before := calls.Load()
	call(verify, q, 400)
	call(verify, map[string]string{"revision": ready.Revision}, 409)
	call(url, b, 400)
	exec("UPDATE admins SET is_bootstrap_superuser=false")
	call(verify, b, 403)
	exec("UPDATE admins SET is_bootstrap_superuser=true")
	exec("UPDATE agents SET capabilities_json='{}'")
	call(verify, b, 409)
	exec(`UPDATE agents SET capabilities_json='{"subscription_delivery":true}'`)
	s.adoptionCheck = func(ctx context.Context, c subpage.Server) (subpage.Report, error) {
		moved := report
		moved.Current = c.Origin
		return moved, nil
	}
	call(verify, b, 502)
	if view().VerifyRevision != retry.VerifyRevision {
		t.Fatal("failed verification lost journal")
	}
	s.adoptionCheck = func(ctx context.Context, c subpage.Server) (subpage.Report, error) {
		exec("UPDATE admins SET is_bootstrap_superuser=false")
		return report, nil
	}
	call(verify, b, 403)
	exec("UPDATE admins SET is_bootstrap_superuser=true")
	s.adoptionCheck = func(ctx context.Context, c subpage.Server) (subpage.Report, error) { return report, nil }
	if res := call(verify, b, 200); res["ok"] != true {
		t.Fatal(res)
	}
	call(verify, b, 409)
	if st := view(); st.State != "linked" || st.VerifyRevision != "" || st.Node != id || before != calls.Load() || len(script) != 0 {
		t.Fatal("verification repeated login or changed node", st)
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM node_install_steps WHERE type='subscription.verify' AND status='success' AND result#>>'{previous_check,error}'='busy'`).Scan(&n); err != nil || n != 1 {
		t.Fatal("original error missing", n, err)
	}
}
