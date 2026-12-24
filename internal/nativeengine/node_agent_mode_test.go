package nativeengine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	modeWithoutAgent = `{"management_mode":"agentless"}`
	modeWithAgent    = `{"management_mode":"axottle_managed"}`
	modeInvitation   = "axe_test_agent_mode_invitation_123456"
)

type agentModeFixture struct {
	*testing.T
	*APIPlane
	exec func(string)
}

func newAgentModeFixture(t *testing.T) agentModeFixture {
	t.Helper()
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("node_install_recipes agent_enrollment_tokens admins admin_projects admin_totp sessions node_current_status") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(fmt.Sprintf(`INSERT INTO admins(id,username,permissions) VALUES
		('operator','alice','["nodes.view","nodes.edit","nodes.operate","nodes.create"]');
		INSERT INTO sessions(id,admin_id,token_hash,expires_at) VALUES ('s','operator','%x',now()+interval '1 hour');
		INSERT INTO admin_projects(admin_id,project_id) VALUES ('operator','p');
		UPDATE agents SET last_heartbeat_at=now()-interval '1 hour',status='offline';
		UPDATE nodes SET ssh_port=2220,ssh_user='ops',ssh_secret_id='unchanged' WHERE id='n';
		INSERT INTO nodes(id,project_id,name,ip,status,management_mode) VALUES
			('other','q','Other','192.0.2.2','active','axottle_managed');
		INSERT INTO agent_enrollment_tokens(id,token_hash,token_prefix,node_id,project_id,expires_at)
			VALUES ('invite','%x','pre','n','p',now()+interval '1 hour');
		INSERT INTO agent_tasks(id,node_id,kind,status,lease_expires_at,finished_at,result_json) VALUES
			('old','n','relay.inspect','succeeded',NULL,'epoch','{"prior":true}'),
			('queue','n','relay.inspect','pending',NULL,NULL,'{}'),
			('expired','n','security.check','leased',now()-interval '1 hour',NULL,'{}'),
			('foreign','other','relay.inspect','pending',NULL,NULL,'{}')`,
		sha256.Sum256([]byte("mode-session")), sha256.Sum256([]byte(modeInvitation))))
	return agentModeFixture{t, NewAPIPlane(db, NewAgentPlane(db, nil)), exec}
}

func (f agentModeFixture) panel(method, path, body string, want int) string {
	f.Helper()
	return f.panelFrom(method, path, strings.NewReader(body), want)
}

func (f agentModeFixture) panelFrom(method, path string, body io.Reader, want int) string {
	f.Helper()
	r := httptest.NewRequest(method, "/api/v1/nodes"+path, body)
	r.Header.Set(nativeSessionHeader, "mode-session")
	r.Header.Set("X-Axottle-Project", "p")
	w := httptest.NewRecorder()
	if !f.Handle(w, r) || w.Code != want {
		f.Fatalf("%s %s: got %d, want %d, %s", method, path, w.Code, want, w.Body.String())
	}
	return w.Body.String()
}

func (f agentModeFixture) agentPost(path, body string, want int) {
	f.Helper()
	const token = "mode-agent-report-test"
	f.agents.authCache[sha256.Sum256([]byte(token))] = AgentIdentity{ID: "a", NodeID: "n", Role: "node", credentialHash: "hash", VerifiedAt: time.Now()}
	r := httptest.NewRequest("POST", "/agent/v1/"+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	if !f.agents.Handle(w, r) || w.Code != want {
		f.Fatalf("%s: got %d, want %d, %s", path, w.Code, want, w.Body.String())
	}
}

func (f agentModeFixture) check(query string, args ...any) {
	f.Helper()
	var ok bool
	if err := f.db.QueryRow(query, args...).Scan(&ok); err != nil || !ok {
		f.Fatalf("expected %s: %v", query, err)
	}
}

func TestNodeAgentModePostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	for _, table := range strings.Fields("node_group_members node_config_contributions connection_bundles remnawave_nodes_snapshot remnawave_connections") {
		f.exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	f.exec(`INSERT INTO node_current_status(node_id,remnawave_status) VALUES('n','disconnected')`)
	checkCard := func(mode, status string, scored bool) {
		t.Helper()
		raw := f.panel("GET", "/n", "", 200)
		var card map[string]any
		if json.Unmarshal([]byte(raw), &card) != nil || card["management_mode"] != mode || card["agent_status"] != status ||
			card["remnawave_status"] != "disconnected" || (card["score"] != nil) != scored {
			t.Fatal("unexpected node state", raw)
		}
	}
	checkCard("axottle_managed", "offline", true)
	wake, unsubscribe := f.agents.SubscribeTaskDone("queue")
	defer unsubscribe()
	change := func(body, want string) {
		t.Helper()
		raw := f.panel("POST", "/n/agent-mode", body, 200)
		var got map[string]any
		if json.Unmarshal([]byte(raw), &got) != nil || len(got) != 2 || got["ok"] != true || got["management_mode"] != want {
			t.Fatal(raw)
		}
	}
	change(modeWithoutAgent, "agentless")
	checkCard("agentless", "agentless", false)
	select {
	case <-wake:
	default:
		t.Fatal("cancellation did not wake the pending task waiter")
	}
	change(modeWithoutAgent, "agentless")
	f.check(`SELECT management_mode='agentless' AND project_id='p' AND status='active'
		AND ssh_port=2220 AND ssh_user='ops' AND ssh_secret_id='unchanged' FROM nodes WHERE id='n'`)
	f.check(`SELECT count(*)=1 AND bool_and(actor_id='alice' AND resource_id='n' AND action='node.agent_mode'
		AND metadata_json @> '{"project_id":"p","from":"axottle_managed","to":"agentless","canceled_tasks":2}') FROM audit_log`)
	f.check(`SELECT count(*)=2 FROM agent_tasks WHERE id IN ('queue','expired') AND status='canceled'
		AND lease_expires_at IS NULL AND finished_at IS NOT NULL AND error_message LIKE '%Без агента%'`)
	raw := f.panel("GET", "/n/agent/tasks/queue?view=summary", "", 200)
	if !strings.Contains(raw, agentlessTaskReason) || strings.Contains(raw, "payload") {
		t.Fatal(raw)
	}
	f.panel("PATCH", "/n", modeWithAgent, 409)
	f.panel("PATCH", "/n", `{"management_mode":"managed","ssh_user":"bad"}`, 409)
	change(modeWithAgent, "axottle_managed")
	checkCard("axottle_managed", "offline", true)
	f.check(`SELECT management_mode='axottle_managed' AND status='active' AND ssh_user='ops' FROM nodes WHERE id='n'`)
	f.check(`SELECT count(*)=2 FROM audit_log`)
	f.check(`SELECT count(*)=2 FROM agent_tasks WHERE node_id='n' AND status='canceled'`)
	f.check(`SELECT status='succeeded' AND result_json='{"prior":true}' AND finished_at='epoch' FROM agent_tasks WHERE id='old'`)
	f.check(`SELECT auth_token_hash='hash' FROM agents WHERE id='a'`)
	f.check(`SELECT NOT EXISTS(SELECT FROM node_install_recipes)`)
	f.check(`SELECT status='pending' FROM agent_tasks WHERE id='foreign'`)
	f.panel("POST", "/n/agent/tasks", `{"kind":"metrics.collect_now"}`, 201)
	got, err := f.agents.leaseNextTask(t.Context(), AgentIdentity{ID: "a", NodeID: "n", Role: "node"}, "")
	if err != nil || got == nil || got.Kind != "metrics.collect_now" {
		t.Fatal(got, err)
	}
}

func TestNodeAgentModeGuardsPostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	f.panel("POST", "/other/agent-mode", modeWithoutAgent, 403)
	f.panel("POST", "/n/agent-mode?project_id=q", modeWithoutAgent, 403)
	f.panel("POST", "", `{"name":"new","country_code":"DE","management_mode":"agentless"}`, 400)
	f.panel("PATCH", "/n", modeWithoutAgent, 409)
	for _, invalid := range []string{`{}`, `{"management_mode":"managed"}`, `{"management_mode":"agentless","ssh_port":2222}`} {
		f.panel("POST", "/n/agent-mode", invalid, 400)
	}
	for _, grants := range []string{`["nodes.edit","nodes.operate"]`, `["nodes.view","nodes.operate"]`, `["nodes.view","nodes.edit"]`} {
		f.exec("UPDATE admins SET permissions='" + grants + "'")
		f.panel("POST", "/n/agent-mode", modeWithoutAgent, 403)
	}
	f.exec(`UPDATE admins SET permissions='["nodes.view","nodes.edit","nodes.operate"]'`)
	for _, conflict := range []struct{ setup, clear string }{
		{`UPDATE nodes SET status='imported' WHERE id='n'`, `UPDATE nodes SET status='active' WHERE id='n'`},
		{`UPDATE nodes SET management_mode='unmanaged' WHERE id='n'`, `UPDATE nodes SET management_mode='axottle_managed' WHERE id='n'`},
		{`UPDATE agents SET last_heartbeat_at=now()`, `UPDATE agents SET last_heartbeat_at='epoch'`},
		{`UPDATE agents SET last_metrics_at=now()`, `UPDATE agents SET last_metrics_at=NULL`},
		{`INSERT INTO node_install_recipes(id,node_id,mode,status) VALUES('setup','n','native_ssh','running')`, `UPDATE node_install_recipes SET status='success'`},
		{`UPDATE agent_tasks SET lease_expires_at=now()+interval '5 minutes' WHERE id='expired'`, `UPDATE agent_tasks SET lease_expires_at='epoch' WHERE id='expired'`},
		{`UPDATE agent_tasks SET status='running' WHERE id='queue'`, `UPDATE agent_tasks SET status='pending' WHERE id='queue'`},
	} {
		f.exec(conflict.setup)
		f.panel("POST", "/n/agent-mode", modeWithoutAgent, 409)
		f.exec(conflict.clear)
	}
	f.check(`SELECT NOT EXISTS(SELECT FROM audit_log)`)
	// A failed audit write must roll back both the mode and cancellations.
	f.exec(`ALTER TABLE audit_log ADD CONSTRAINT reject_audit CHECK (false)`)
	f.panel("POST", "/n/agent-mode", modeWithoutAgent, 503)
	f.check(`SELECT count(*)=2 FROM nodes WHERE management_mode='axottle_managed'`)
	f.check(`SELECT count(*)=0 FROM agent_tasks WHERE status='canceled'`)
}

func TestNodeAgentModeCachedAgentPostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	const token = "mode-agent-credential"
	hash, err := bcrypt.GenerateFromPassword([]byte(token), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("UPDATE agents SET auth_token_hash=$1, auth_token_prefix=$2", string(hash), token[:12]); err != nil {
		t.Fatal(err)
	}
	request := func(p *AgentPlane, method, path, body string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, "/agent/v1/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		if !p.Handle(w, req) || w.Code != want {
			t.Fatalf("%s: got %d, want %d, %s", path, w.Code, want, w.Body.String())
		}
	}
	other := NewAgentPlane(f.db, nil)
	request(f.agents, "POST", "identity", "", 204)
	request(other, "POST", "identity", "", 204)
	f.panel("POST", "/n/agent-mode", modeWithoutAgent, 200)
	if len(f.agents.authCache) != 0 {
		t.Fatal("local cache still authorizes the node")
	}
	request(f.agents, "POST", "identity", "", 401)
	request(other, "POST", "heartbeat", "{}", 401)
	request(other, "GET", "tasks/poll?wait=0", "", 401)
	request(other, "POST", "tasks/queue/result", `{"status":"succeeded"}`, 401)
	request(other, "POST", "enroll", `{"enrollment_token":"`+modeInvitation+`"}`, 409)
	f.panel("POST", "/n/agent/enrollment-token", "{}", 409)
	f.panel("POST", "/n/agent/tasks", `{"kind":"metrics.collect_now"}`, 409)
	f.check(`SELECT count(*)=1 AND bool_and(used_at IS NULL AND revoked_at IS NULL) FROM agent_enrollment_tokens`)
	f.check(`SELECT count(*)=4 FROM agent_tasks`)
	// Simulate an old long poll and a task inserted by a legacy producer.
	f.exec(`INSERT INTO agent_tasks(id,node_id,kind) VALUES ('late','n','relay.inspect')`)
	ident := AgentIdentity{ID: "a", NodeID: "n", Role: "node", credentialHash: "hash", VerifiedAt: time.Now()}
	if task, err := other.leaseNextTask(t.Context(), ident, ""); err != nil || task != nil {
		t.Fatal(task, err)
	}
	request(other, "POST", "tasks/late/result", `{"status":"succeeded"}`, 401)
	f.check(`SELECT status='pending' AND finished_at IS NULL FROM agent_tasks WHERE id='late'`)
	f.panel("POST", "/n/agent-mode", modeWithAgent, 200)
	f.check(`SELECT status='canceled' AND finished_at IS NOT NULL FROM agent_tasks WHERE id='late'`)
	request(f.agents, "POST", "identity", "", 204)
	request(f.agents, "POST", "tasks/queue/result", `{"status":"succeeded"}`, 410)
	f.check(`SELECT status='canceled' FROM agent_tasks WHERE id='queue'`)
	f.exec("UPDATE nodes SET status='removed' WHERE id='n'")
	request(f.agents, "POST", "identity", "", 401)
	f.exec("UPDATE nodes SET status='active' WHERE id='n'")
	request(other, "POST", "identity", "", 204)
	// Re-enrollment keeps the agent ID but replaces the credential.
	request(f.agents, "POST", "enroll", `{"enrollment_token":"`+modeInvitation+`"}`, 200)
	request(other, "POST", "identity", "", 401)
	request(other, "GET", "tasks/poll?wait=0", "", 401)
}

type modeTestUpload func([]byte) (int, error)

func (read modeTestUpload) Read(buf []byte) (int, error) { return read(buf) }

func (f agentModeFixture) checkUnchanged() {
	f.Helper()
	f.check(`SELECT management_mode='axottle_managed' FROM nodes WHERE id='n'`)
	f.check(`SELECT status='pending' AND finished_at IS NULL FROM agent_tasks WHERE id='queue'`)
	f.check(`SELECT NOT EXISTS(SELECT FROM audit_log WHERE action='node.agent_mode')`)
}

func TestNodeAgentModeRevokedAccessPostgres(t *testing.T) {
	for _, tc := range []struct{ name, revoke string }{
		{"permission", `UPDATE admins SET permissions='["nodes.view","nodes.edit"]' WHERE id='operator'`},
		{"project", `DELETE FROM admin_projects WHERE admin_id='operator' AND project_id='p'`},
		{"session", `DELETE FROM sessions WHERE id='s'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAgentModeFixture(t)
			body := modeTestUpload(func(buf []byte) (int, error) {
				f.exec(tc.revoke)
				return copy(buf, modeWithoutAgent), io.EOF
			})
			f.panelFrom("POST", "/n/agent-mode", body, 403)
			f.checkUnchanged()
		})
	}
}

func TestNodeAgentModeFreshReportsPostgres(t *testing.T) {
	for _, report := range []string{"services", "result"} {
		t.Run(report, func(t *testing.T) {
			f := newAgentModeFixture(t)
			// A delayed sample or task completion still proves contact at receipt.
			if report == "services" {
				f.exec("CREATE TABLE node_services (LIKE public.node_services INCLUDING ALL)")
				f.agentPost("services", `{"timestamp":"2020-01-01T00:00:00Z","services":[{"name":"nginx.service","state":"active"}]}`, 200)
				f.check(`SELECT state='active' FROM node_services WHERE node_id='n' AND name='nginx.service'`)
			} else {
				f.exec(`UPDATE agent_tasks SET created_at='epoch' WHERE id='expired'`)
				job, err := f.agents.leaseNextTask(t.Context(), AgentIdentity{ID: "a", NodeID: "n", Role: "node"}, "")
				if err != nil || job == nil || job.ID != "expired" {
					t.Fatal(job, err)
				}
				f.agentPost("tasks/expired/result", `{"status":"succeeded","finished_at":"2020-01-01T00:00:00Z"}`, 200)
				f.check(`SELECT status='succeeded' FROM agent_tasks WHERE id='expired'`)
			}
			f.panel("POST", "/n/agent-mode", modeWithoutAgent, 409)
			f.checkUnchanged()
			f.check(`SELECT last_heartbeat_at<now()-interval '3 minutes' AND last_metrics_at IS NULL FROM agents WHERE id='a'`)
			f.exec(`UPDATE nodes SET last_seen_at=now()-interval '4 minutes' WHERE id='n'`)
			f.panel("POST", "/n/agent-mode", modeWithoutAgent, 200)
		})
	}
}

func TestNodeAgentModeCanceledSitePostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	for _, table := range strings.Fields("node_domains node_ips decoy_site_deployments decoy_site_templates") {
		f.exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	f.exec(`UPDATE nodes SET domain='site.example.org',ip='5.6.7.8',cert_not_after=now()+interval '40 days' WHERE id='n';
		UPDATE agents SET capabilities_json='{"can_site_install":true,"can_site_local_tls":true}',last_heartbeat_at=now(),status='online';
		INSERT INTO decoy_site_templates(id,slug,name) VALUES ('old','huelab','Huelab'),('new','inkdown','Inkdown');
		INSERT INTO decoy_site_deployments(id,node_id,template_id,domain,deploy_status,deployed_path,last_deployed_at,metadata_json)
		VALUES ('site','n','old','site.example.org','deployed','/old/current','epoch','{"active_version":"v1","local_tls":true}')`)
	f.install = &nodeInstaller{lookup: func(context.Context, string) ([]string, error) { return []string{"5.6.7.8"}, nil }}
	schedule := func() string {
		t.Helper()
		v, err := f.siteReadiness(t.Context(), "n")
		if err != nil || !v.CanEnable {
			t.Fatal(v, err)
		}
		task, err := f.scheduleSite(t.Context(), v, "new", "alice")
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	task := schedule()
	f.exec(`UPDATE agents SET last_heartbeat_at=now()-interval '10 minutes',status='offline'`)
	// A failed mode change must also roll back the deployment cancellation.
	f.exec(`ALTER TABLE audit_log ADD CONSTRAINT reject_audit CHECK (false)`)
	f.panel("POST", "/n/agent-mode", modeWithoutAgent, 503)
	f.checkUnchanged()
	f.check(`SELECT deploy_status='installing' AND metadata_json->>'last_task_status'='pending'
		FROM decoy_site_deployments WHERE id='site'`)
	f.exec(`ALTER TABLE audit_log DROP CONSTRAINT reject_audit`)
	f.panel("POST", "/n/agent-mode", modeWithoutAgent, 200)
	f.panel("POST", "/n/agent-mode", modeWithAgent, 200)
	f.exec(`UPDATE agents SET last_heartbeat_at=now(),status='online'`)
	f.agentPost("tasks/"+task+"/result", `{"status":"succeeded"}`, 410)
	var state struct {
		Deployment struct {
			Status   string `json:"deploy_status"`
			Metadata map[string]any
		}
		Validation struct {
			CanEnable bool `json:"can_enable"`
		}
	}
	raw := f.panel("GET", "/n/selfsteal", "", 200)
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatal(err)
	}
	meta := state.Deployment.Metadata
	if !state.Validation.CanEnable || state.Deployment.Status != "deployed" || meta["last_task_id"] != task ||
		meta["last_task_status"] != "canceled" || meta["requested_template_id"] != nil || meta["active_version"] != "v1" {
		t.Fatal(raw)
	}
	f.check(`SELECT enabled AND template_id='old' AND deployed_path='/old/current' AND last_deployed_at='epoch'
		AND metadata_json @> '{"local_tls":true}' FROM decoy_site_deployments WHERE id='site'`)
	if schedule() == task {
		t.Fatal("retry reused canceled task")
	}
	f.check(`SELECT status='canceled' AND finished_at IS NOT NULL AND error_message=$2
		FROM agent_tasks WHERE id=$1`, task, agentlessTaskReason)
}

func TestNodeAgentModeInFlightPostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	const token = "mode-in-flight-credential"
	f.agents.authCache[sha256.Sum256([]byte(token))] = AgentIdentity{ID: "a", NodeID: "n", Role: "node", credentialHash: "hash", VerifiedAt: time.Now()}
	// The agent authenticated with a valid token before the operator's POST.
	// A legacy producer then inserts work while the body is in flight.
	body := modeTestUpload(func(buf []byte) (int, error) {
		f.panel("POST", "/n/agent-mode", modeWithoutAgent, 200)
		f.exec(`INSERT INTO agent_tasks(id,node_id,kind) VALUES ('late','n','relay.inspect')`)
		return copy(buf, `{"status":"succeeded"}`), io.EOF
	})
	r := httptest.NewRequest("POST", "/agent/v1/tasks/late/result", body)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	if !f.agents.Handle(w, r) || w.Code != 410 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.check(`SELECT status='pending' AND finished_at IS NULL FROM agent_tasks WHERE id='late'`)
}

func TestPartialServiceUpdatesPostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	f.exec("CREATE TABLE node_services (LIKE public.node_services INCLUDING ALL)")
	f.agentPost("services", `{"timestamp":"2020-01-02T00:00:00Z","services":[{"name":"nginx.service","state":"active"},{"name":"ufw.service","state":"inactive"}]}`, 200)
	f.agentPost("services", `{"timestamp":"2020-01-03T00:00:00Z","services":[{"name":"ufw.service","state":"active"}]}`, 200)
	f.agentPost("services", `{"timestamp":"2020-01-01T00:00:00Z","services":[{"name":"nginx.service","state":"failed"},{"name":"caddy.service","state":"inactive"}]}`, 200)
	f.check(`SELECT services_json='{"nginx.service":"active","ufw.service":"active","caddy.service":"inactive"}'::jsonb FROM node_current_status WHERE node_id='n' `)
}

func TestConnectionAgentRegistrationPostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	f.exec("UPDATE agents SET node_id=NULL,role='remnawave',remnawave_connection_id='conn' WHERE id='a'")
	const sample = "sample-connection-agent"
	f.agents.authCache[sha256.Sum256([]byte(sample))] = AgentIdentity{ID: "a", Role: "remnawave", RemnawaveConnectionID: "conn", credentialHash: "hash", VerifiedAt: time.Now()}
	r := httptest.NewRequest("POST", "/agent/v1/identity", nil)
	r.Header.Set("Authorization", "Bearer "+sample)
	if _, ok := f.agents.authenticate(r); !ok {
		t.Fatal("current registration rejected")
	}
	f.exec("DELETE FROM agents WHERE id='a'")
	if _, ok := f.agents.authenticate(r); ok {
		t.Fatal("deleted registration retained")
	}
}

func TestPasswordChangeQuotaAcrossRequestsPostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	for i := 0; i < 6; i++ {
		req := httptest.NewRequest("POST", "/api/v1/auth/change-password", strings.NewReader(`{"old_password":"unused","new_password":"changed-password-fixture"}`))
		req.Header.Set(nativeSessionHeader, "mode-session")
		w := httptest.NewRecorder()
		want := 400
		if i == 5 {
			want = 429
		}
		if !f.Handle(w, req) || w.Code != want {
			t.Fatalf("step %d: %d", i, w.Code)
		}
	}
}
