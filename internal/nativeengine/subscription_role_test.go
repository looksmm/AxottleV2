package nativeengine

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/subpage"
	"golang.org/x/crypto/bcrypt"
)

const agentToken = "test-fixture-subscription-agent"

func subscriptionFixture(t *testing.T) (*sql.DB, func(string), *APIPlane, *AgentPlane, subpage.Server, func(subpage.Server), []byte) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("admins admin_projects admin_totp sessions remnawave_connections secrets franchise_services franchise_claims node_domains subscription_page_instances decoy_site_deployments flow_blocks") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	api := NewAPIPlane(db, NewAgentPlane(db, nil))
	peer := NewAgentPlane(db, nil)

	hash, err := bcrypt.GenerateFromPassword([]byte(agentToken), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	exec(fmt.Sprintf(`INSERT INTO admins(id,username,permissions,is_bootstrap_superuser) VALUES ('me','owner','["*"]',true),('b','staff','["*"]',false);
 INSERT INTO sessions(id,admin_id,token_hash,expires_at) VALUES('s1','me','%x',now()+interval '1 hour'),('s2','b','%x',now()+interval '1 hour');
 INSERT INTO admin_projects(admin_id,project_id) VALUES('me','p'),('b','p');
 INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted) VALUES ('rw','p','Live','https://panel.example.org/api/','other');
 UPDATE nodes SET ip='11.22.33.44' WHERE id='n';
 UPDATE agents SET auth_token_hash='%s',auth_token_prefix='%s',capabilities_json='{"subscription_delivery":true}' WHERE id='a'`,
		sha256.Sum256([]byte("owner")), sha256.Sum256([]byte("staff")), hash, agentToken[:12]))
	dir := t.TempDir()
	path := filepath.Join(dir, "inventory")
	cfg := subpage.Server{Project: "p", Connection: "rw", TargetNodeID: "n", TargetAgentID: "a", Domain: "sub.example.org", Target: "11.22.33.44", Origin: "11.22.33.45", Prefix: "sub", OriginKey: "SHA256:" + strings.Repeat("a", 43), Identity: "/test/private-key", PageTokenFile: filepath.Join(dir, "page")}
	t.Setenv("AXOTTLE_SUBSCRIPTION_SERVER", path)
	save := func(cfg subpage.Server) {
		raw, _ := json.Marshal(cfg)
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save(cfg)
	const secret = "fixture-page-credential"
	if err := os.WriteFile(cfg.PageTokenFile, []byte(`{"PanelURL":"https://panel.example.org","Token":"`+secret+`"}`), 0600); err != nil {
		t.Fatal(err)
	}

	return db, exec, api, peer, cfg, save, hash
}

func TestSubscriptionRolePostgres(t *testing.T) {
	db, exec, api, peer, cfg, save, hash := subscriptionFixture(t)
	const secret = "fixture-page-credential"
	r := httptest.NewRequest("POST", "/?connection_id=rw", nil)
	r.Header.Set("Authorization", "Bearer owner")
	r.Header.Set("X-Axottle-Project", "p")
	run := func(method, path, data string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/agent/v1/tasks/"+path, strings.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+agentToken)
		if !peer.Handle(rr, req) {
			t.Fatal("unhandled agent task")
		}
		return rr
	}
	poll := func(want int) leasedTaskEnvelope {
		rr := run("GET", "poll?wait=0", "")
		var task leasedTaskEnvelope
		if rr.Code != want || want == 200 && (json.Unmarshal(rr.Body.Bytes(), &task) != nil || rr.Header().Get("Cache-Control") != "private, no-store") {
			t.Fatalf("bad poll status %d, want %d", rr.Code, want)
		}
		return task
	}
	enqueue := func(kind, want string) string {
		id := "tk_" + randomHex(12)
		status, err := api.queueRoleTask(t.Context(), r, "me", &cfg, id, "subscription."+kind)
		if err != nil || status.State != want {
			t.Fatalf("queue %s: %v %v", kind, status, err)
		}
		return id
	}
	checkDB := func(id, want string) {
		var status, raw string
		if err := db.QueryRow("SELECT status,row_to_json(t)::text FROM agent_tasks t WHERE id=$1", id).Scan(&status, &raw); err != nil || status != want || strings.Contains(raw, secret) || strings.Contains(raw, string(hash)) || strings.Contains(raw, "panel.example.org") {
			t.Fatalf("task state %s want %s, error %v or unexpected private data", status, want, err)
		}
	}
	result := func(id string, code int) {
		rr := run("POST", id+"/result", `{"status":"succeeded","error":"`+secret+`","result":{"Token":"`+secret+`","Domain":"sub.example.org","Target":"11.22.33.44","Origin":"11.22.33.45","Prefix":"sub","Installation":"running","Current":"`+secret+`"}}`)
		if rr.Code != code {
			t.Fatalf("status %d expected %d", rr.Code, code)
		}
	}
	id := enqueue("install", "ready")
	checkDB(id, "pending")
	result(id, 410)
	enqueue("install", "busy")
	task := poll(200)
	var data map[string]string
	if task.ID != id || json.Unmarshal(task.Payload, &data) != nil || data["Token"] != secret || data["PanelURL"] != "https://panel.example.org" || data["axottle_expected_agent_id"] != "a" {
		t.Fatal("bad installation envelope")
	}
	poll(204)
	checkDB(id, "leased")
	result(id, 200)
	result(id, 410)
	checkDB(id, "succeeded")
	enqueue("install", "busy")
	retry := enqueue("check", "ready")
	if poll(200).ID != retry {
		t.Fatal("missing verification")
	}
	exec(`UPDATE agent_tasks SET status='succeeded',result_json='{"Installation":"failed"}',finished_at=clock_timestamp() WHERE status='leased'`)
	id = enqueue("check", "ready")
	task = poll(200)
	if task.ID != id || strings.Contains(string(task.Payload), "Token") || strings.Contains(string(task.Payload), "PanelURL") {
		t.Fatal("check carried private fields")
	}
	exec("UPDATE agent_tasks SET lease_expires_at=now()-interval '1 second' WHERE status='leased'")
	poll(204)
	result(id, 410)
	if _, err := db.Exec(cancelExpiredRoles); err != nil {
		t.Fatal(err)
	}
	checkDB(id, "canceled")
	id = enqueue("install", "ready")
	poll(200)
	exec("UPDATE agents SET enrolled_at=clock_timestamp()")
	result(id, 410)
	exec("UPDATE agent_tasks SET lease_expires_at=now()-interval '1 second',leased_at=now()-interval '17 minutes' WHERE status='leased'")
	cfg.TargetEnrollment = "old"
	if _, err := api.queueRoleTask(t.Context(), r, "me", &cfg, "stale", "subscription.install"); err != subpage.ErrChanged {
		t.Fatal("accepted stale confirmation")
	}
	cfg.TargetEnrollment = ""
	for _, tc := range []struct{ name, change, restore string }{
		{"owner revoked", "UPDATE admins SET is_bootstrap_superuser=false WHERE id='me'", "UPDATE admins SET is_bootstrap_superuser=true WHERE id='me'"},
		{"session expired", "UPDATE sessions SET expires_at=now()", "UPDATE sessions SET expires_at=now()+interval '1 hour'"},
		{"binding changed", "UPDATE nodes SET ip='11.22.33.99'", "UPDATE nodes SET ip='11.22.33.44'"},
		{"endpoint changed", "UPDATE remnawave_connections SET api_url='https://other.example.org'", "UPDATE remnawave_connections SET api_url='https://panel.example.org/api/'"},
		{"registration changed", "UPDATE agents SET capabilities_json='{}'", "UPDATE agents SET capabilities_json='{\"subscription_delivery\":true}'"},
		{"too late", "UPDATE agent_tasks SET created_at=now()-interval '2 minutes' WHERE status='pending'", "SELECT 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := enqueue("install", "ready")
			exec(tc.change)
			defer exec(tc.restore)
			poll(204)
			checkDB(id, "canceled")
		})
	}
	id = enqueue("install", "ready")
	cfg.Prefix = "changed"
	save(cfg)
	poll(204)
	checkDB(id, "canceled")
	exec("UPDATE agents SET last_heartbeat_at=now()-interval '10 minutes'")
	enqueue("check", "offline")
	exec("UPDATE agents SET last_heartbeat_at=now(),capabilities_json='{}'")
	enqueue("check", "unsupported")
	exec("UPDATE nodes SET management_mode='agentless'")
	enqueue("check", "mismatch")
	rr := httptest.NewRecorder()
	r.Header.Set("Authorization", "Bearer staff")
	api.subscriptionServer(rr, r)
	if rr.Code != 403 {
		t.Fatalf("staff response %d", rr.Code)
	}
}

func TestDeliveryAudit(t *testing.T) {
	for _, tc := range []struct {
		action string
		report subpage.Report
		err    error
		event  string
		ok     bool
	}{
		{"move", subpage.Report{Checked: 1}, nil, "move", true},
		{"move", subpage.Report{Ready: true}, subpage.ErrDNS, "move", false},
		{"rollback", subpage.Report{}, nil, "rollback", true},
		{"rollback", subpage.Report{}, subpage.ErrNotReady, "rollback", false},
		{"install", subpage.Report{Installation: "running"}, nil, "install_started", true},
		{"install", subpage.Report{Installation: "failed"}, nil, "install", false},
		{"update", subpage.Report{Ready: false}, nil, "update", false},
		{"update", subpage.Report{Ready: true}, nil, "update", true},
	} {
		event, ok := deliveryAudit(tc.action, tc.report, tc.err)
		if event != "subscription_server."+tc.event || ok != tc.ok {
			t.Errorf("%s: got %s, success %t", tc.action, event, ok)
		}
	}
}
