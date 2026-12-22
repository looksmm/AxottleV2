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

func TestSetupDeliveryPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("admins admin_projects admin_totp sessions remnawave_connections secrets franchise_claims") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(fmt.Sprintf(`INSERT INTO admins(id,username,permissions,is_bootstrap_superuser) VALUES ('me','owner','["*"]',true),('b','staff','["*"]',false);
 INSERT INTO sessions(id,admin_id,token_hash,expires_at) VALUES('s1','me','%x',now()+interval '1 hour'),('s2','b','%x',now()+interval '1 hour');
 INSERT INTO admin_projects(admin_id,project_id) VALUES('me','p'),('b','p');
 INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted) VALUES ('rw','p','Live','https://panel.example.org/api/','other');
 UPDATE nodes SET ip='11.22.33.44',domain='sub.example.org',node_type='subscription',runtime_mode='subscription_page', connection_id='rw' WHERE id='n';
 UPDATE agents SET capabilities_json='{"subscription_delivery":true}' WHERE id='a'`, sha256.Sum256([]byte("owner")), sha256.Sum256([]byte("staff"))))
	api := NewAPIPlane(db, NewAgentPlane(db, nil))
	peer := NewAgentPlane(db, nil)
	var err error
	api.Secrets, err = secretstore.New(db, strings.Repeat("x", 36))
	if err != nil {
		t.Fatal(err)
	}
	api.agents.Secrets, peer.Secrets = api.Secrets, api.Secrets
	t.Setenv("AXOTTLE_SUBSCRIPTION_SERVER", "")
	cfg := subpage.Server{Project: "p", Connection: "rw", Domain: "sub.example.org", Target: "11.22.33.40", Origin: "11.22.33.45", Prefix: "sub", OriginKey: "SHA256:" + strings.Repeat("a", 43), Identity: "/test/private-key", TargetKey: "SHA256:" + strings.Repeat("b", 43)}
	path := filepath.Join(t.TempDir(), "inventory")
	raw, _ := json.Marshal(cfg)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	const secret = "fixture-only-separate-page"
	const route = "/api/v1/subscription-page/server?connection_id=rw"
	const node = "&node_id=n"
	const bind = node + "&view=binding"
	type reply struct {
		Binding       bindingView
		OK, Available bool
		Active        *bool
		Target        string
		SetupNode     string `json:"setup_node"`
		Server        *subpage.Report
	}
	request := func(user, query, body string, want int) reply {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, route+query, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+user)
		req.Header.Set("X-Axottle-Project", "p")
		out := httptest.NewRecorder()
		var got reply
		if !api.Handle(out, req) || out.Code != want || json.Unmarshal(out.Body.Bytes(), &got) != nil || strings.Contains(out.Body.String(), secret) {
			t.Fatalf("%s %s returned %d, want %d", method, query, out.Code, want)
		}
		return got
	}
	ctx := t.Context()
	api.bindingOrigin = func(context.Context, subpage.Server) (string, error) {
		t.Fatal("unexpected access to the primary")
		return "", nil
	}
	if got := request("owner", "&view=setup", "", 200); got.Active != nil || !got.Available || got.Target != "" {
		t.Fatal("fresh setup")
	}
	request("staff", node, "", 403)
	request("staff", "&view=setup", "", 403)
	request("owner", "&node_id=other", "", 409)
	request("owner", node+"&view=agent", "", 409)
	if got := request("owner", node, "", 200); got.SetupNode != "n" || got.Server != nil {
		t.Fatal("wrong node scope")
	}
	v := request("owner", bind, "", 200).Binding
	if v.State != "ready" || v.Current != "" || v.Origin != "" || v.SetupNode != "n" {
		t.Fatal("unexpected binding", v)
	}
	in := bindingInput{Action: "bind", Revision: v.Revision, Domain: v.Domain, Node: "n", Token: secret, Prefix: "sub", Origin: v.Target}
	post := func(code int) { t.Helper(); body, _ := json.Marshal(in); request("owner", bind, string(body), code) }
	post(422)
	in.Origin = cfg.Origin
	post(200)
	post(409)
	base, err := setupDeliveryServer(ctx, db, "p", "rw", "n")
	if err != nil {
		t.Fatal(err)
	}
	bound, err := effectiveServer(ctx, db, base)
	if err != nil || bound.SetupNode != "n" || bound.Origin != cfg.Origin || bound.Prefix != "sub" {
		t.Fatal("wrong binding", err)
	}
	noCall := func(context.Context, string) (subpage.AgentStatus, subpage.TargetState, error) {
		t.Fatal("DNS or SSH operation")
		return subpage.AgentStatus{}, subpage.TargetState{}, nil
	}
	for _, op := range []string{"move", "rollback", "update"} {
		if _, err := bound.RunWithAgent(ctx, op, "", cfg.Domain, noCall); err == nil {
			t.Fatal("accepted", op)
		}
	}
	r := httptest.NewRequest("POST", route+node, nil)
	r.Header.Set("X-Axottle-Project", "p")
	r.Header.Set("Authorization", "Bearer owner")
	id := "tk_" + randomHex(12)
	agent, err := api.queueRoleTask(ctx, r, "me", bound, id, "subscription.install")
	if err != nil || agent.State != "ready" {
		t.Fatal(agent, err)
	}
	ident := AgentIdentity{ID: "a", NodeID: "n", Role: "node", credentialHash: "hash"}
	task, err := peer.leaseNextTask(ctx, ident, "")
	if err != nil || task == nil || task.ID != id || !strings.Contains(string(task.Payload), secret) {
		t.Fatal("unable to dispatch", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	status, _, ok, err := roleResult(ctx, tx, ident, id, "succeeded", []byte(`{"Domain":"sub.example.org","Target":"11.22.33.44","Origin":"11.22.33.45","Prefix":"sub","Installation":"running"}`))
	if err != nil || !ok || status != "succeeded" {
		t.Fatal(status, err)
	}
	tx.Rollback()
	t.Setenv("AXOTTLE_SUBSCRIPTION_SERVER", path)
	main, err := effectiveServer(ctx, db, &cfg)
	if err != nil || main.TargetNodeID != "" || main.Target != cfg.Target || main.TargetKey != cfg.TargetKey {
		t.Fatal("changed the primary")
	}
	if request("owner", bind, "", 200).Binding.State != "busy" {
		t.Fatal("missed pending work")
	}
	api.bindingOrigin = func(context.Context, subpage.Server) (string, error) { return cfg.Target, nil }
	if got := request("owner", "&view=setup", "", 200); got.Active == nil || !*got.Active || got.Target != cfg.Target {
		t.Fatal("missing active server")
	}
	if api.validateSubscriptionSetup(ctx, "p", "rw", cfg.Domain, cfg.Target) == nil || api.validateSubscriptionSetup(ctx, "p", "rw", cfg.Domain, cfg.Origin) == nil {
		t.Fatal("accepted active host")
	}
	api.bindingOrigin = func(context.Context, subpage.Server) (string, error) { return "", subpage.ErrDNS }
	if api.validateSubscriptionSetup(ctx, "p", "rw", cfg.Domain, cfg.Target) == nil {
		t.Fatal("unconfirmed reuse")
	}
	exec("UPDATE agent_tasks SET status='canceled',leased_at=now()-interval '17 minutes'")
	cfg.Target = bound.Target
	raw, _ = json.Marshal(cfg)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	api.bindingOrigin = func(context.Context, subpage.Server) (string, error) { return cfg.Target, nil }
	retired := request("owner", bind, "", 200).Binding
	if retired.State != "mismatch" || retired.Mode != "agent" {
		t.Fatal("old binding not accessible for detach", retired)
	}
	in = bindingInput{Action: "unbind", Domain: retired.Domain, Revision: retired.Revision}
	post(200)
	if after := request("owner", bind, "", 200).Binding; after.Mode != "ssh" || after.State != "active" {
		t.Fatal("did not preserve live access", after)
	}
	exec("UPDATE nodes SET node_type='worker'")
	request("owner", node, "", 409)
}
