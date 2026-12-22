package nativeengine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

func TestDeliveryBindingPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("admins admin_projects admin_totp sessions remnawave_connections secrets") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(fmt.Sprintf(`INSERT INTO admins(id,username,permissions,is_bootstrap_superuser) VALUES ('me','owner','["*"]',true),('b','staff','["*"]',false);
 INSERT INTO sessions(id,admin_id,token_hash,expires_at) VALUES('s1','me','%x',now()+interval '1 hour'),('s2','b','%x',now()+interval '1 hour');
 INSERT INTO admin_projects(admin_id,project_id) VALUES('me','p'),('b','p');
 INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted) VALUES ('rw','p','Live','https://panel.example.org/api/','other');
 UPDATE nodes SET ip='11.22.33.44' WHERE id='n';
 UPDATE agents SET capabilities_json='{"subscription_delivery":true}' WHERE id='a'`,
		sha256.Sum256([]byte("owner")), sha256.Sum256([]byte("staff"))))
	cfg := subpage.Server{Project: "p", Connection: "rw", Domain: "sub.example.org", Target: "11.22.33.44", Origin: "11.22.33.45", Prefix: "sub", OriginKey: "SHA256:" + strings.Repeat("a", 43), Identity: "/test/private-key", PanelBinding: true}
	path := filepath.Join(t.TempDir(), "inventory")
	t.Setenv("AXOTTLE_SUBSCRIPTION_SERVER", path)
	save := func() {
		raw, _ := json.Marshal(cfg)
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save()
	api := NewAPIPlane(db, NewAgentPlane(db, nil))
	peer := NewAgentPlane(db, nil)
	var err error
	api.Secrets, err = secretstore.New(db, strings.Repeat("x", 36))
	if err != nil {
		t.Fatal(err)
	}
	peer.Secrets, api.agents.Secrets = api.Secrets, api.Secrets
	current := cfg.Origin
	api.bindingOrigin = func(context.Context, subpage.Server) (string, error) { return current, nil }
	const token = "test-page-not-for-history"
	const route = "/api/v1/subscription-page/server?connection_id=rw&view=binding"
	req := func(user, body string, want int) bindingView {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, route, strings.NewReader(body))
		r.Header.Set("X-Axottle-Project", "p")
		r.Header.Set("Authorization", "Bearer "+user)
		w := httptest.NewRecorder()
		var response struct {
			Binding bindingView
			OK      bool
		}
		if !api.Handle(w, r) || w.Code != want || json.Unmarshal(w.Body.Bytes(), &response) != nil || strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), cfg.Identity) || want == 200 && body != "" && !response.OK {
			t.Fatalf("unexpected binding response: %s %d expected %d", method, w.Code, want)
		}
		return response.Binding
	}
	get := func() bindingView { return req("owner", "", 200) }
	bind := func(v bindingView) string {
		b, _ := json.Marshal(bindingInput{Action: "bind", Revision: v.Revision, Domain: v.Domain, Node: "n", Token: token})
		return string(b)
	}
	req("staff", "", 403)
	v := get()
	if v.Mode != "pending" || v.State != "ready" || v.Node == nil || v.Node.ID != "n" || v.HasToken || v.PanelURL != "https://panel.example.org" {
		t.Fatal("unexpected candidate")
	}
	initial := bind(v)
	req("staff", initial, 403)
	current = cfg.Target
	if get().State != "active" {
		t.Fatal("active DNS missing")
	}
	req("owner", initial, 409)
	current = ""
	req("owner", initial, 502)
	current = cfg.Origin
	exec("INSERT INTO nodes(id,project_id,name,ip,status,management_mode) VALUES ('two','p','Other','11.22.33.44','active','axottle_managed')")
	if duplicate := get(); duplicate.State != "mismatch" || duplicate.Node != nil {
		t.Fatal("selected an ambiguous IP")
	}
	req("owner", initial, 409)
	exec("UPDATE nodes SET status='removed' WHERE id='two'")
	exec("UPDATE agents SET enrolled_at=clock_timestamp()")
	req("owner", initial, 409)
	initial = bind(get())
	exec("ALTER TABLE audit_log ADD CONSTRAINT reject_audit CHECK (action<>'subscription_server.bind')")
	req("owner", initial, 503)
	var n int
	if err := db.QueryRow("SELECT count(*) FROM secrets").Scan(&n); err != nil || n != 0 {
		t.Fatal("secret survived rollback")
	}
	exec("ALTER TABLE audit_log DROP CONSTRAINT reject_audit")
	req("owner", initial, 200)
	req("owner", initial, 409)
	v = get()
	if !v.HasToken || v.Mode != "agent" || v.State != "ready" {
		t.Fatal("missing saved binding")
	}
	bound, err := effectiveServer(t.Context(), db, &cfg)
	if err != nil || bound.TargetAgentID != "a" || bound.TargetKey != "" || bound.PageTokenFile != "" {
		t.Fatal("incorrect effective target", err)
	}
	r := httptest.NewRequest("POST", route, nil)
	r.Header.Set("X-Axottle-Project", "p")
	r.Header.Set("Authorization", "Bearer owner")
	id := "tk_" + randomHex(12)
	agent, err := api.queueRoleTask(t.Context(), r, "me", bound, id, "subscription.install")
	if err != nil || agent.State != "ready" {
		t.Fatal(agent, err)
	}
	if get().State != "busy" {
		t.Fatal("lost in-flight operation")
	}
	ident := AgentIdentity{ID: "a", NodeID: "n", Role: "node", credentialHash: "hash"}
	task, err := peer.leaseNextTask(t.Context(), ident, "")
	if err != nil || task == nil || task.ID != id || !strings.Contains(string(task.Payload), token) {
		t.Fatal("second Core could not dispatch installation", err)
	}
	for _, table := range []string{"agent_tasks", "audit_log", "secrets", "system_settings"} {
		var leaked bool
		if err := db.QueryRow("SELECT EXISTS(SELECT FROM "+table+" t WHERE row_to_json(t)::text LIKE $1)", "%"+token+"%").Scan(&leaked); err != nil || leaked {
			t.Fatal("unexpected content in", table, err)
		}
	}
	exec("UPDATE agent_tasks SET status='canceled',leased_at=now()-interval '17 minutes'")
	exec("UPDATE agents SET enrolled_at=clock_timestamp()")
	if get().State != "mismatch" {
		t.Fatal("registration change not reflected")
	}
	agent, err = api.queueRoleTask(t.Context(), r, "me", bound, "other", "subscription.install")
	if err != nil || agent.State != "mismatch" {
		t.Fatal("binding followed replacement registration")
	}
	v = get()
	unbind, _ := json.Marshal(bindingInput{Action: "unbind", Revision: v.Revision, Domain: v.Domain})
	req("owner", string(unbind), 200)
	req("owner", initial, 409)
	if after := get(); after.Mode != "pending" || after.HasToken {
		t.Fatal("did not return to pending mode")
	}
	if err := db.QueryRow("SELECT count(*) FROM secrets").Scan(&n); err != nil || n != 1 {
		t.Fatal("archived credential was lost")
	}
	cfg.PanelBinding = false
	cfg.TargetKey = "SHA256:" + strings.Repeat("t", 43)
	save()
	if get().Mode != "ssh" {
		t.Fatal("legacy SSH binding lost")
	}
}
