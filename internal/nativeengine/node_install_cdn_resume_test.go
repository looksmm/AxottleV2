package nativeengine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Simulate an interrupted installation using the same recipe, enrollment,
// task and deployment rows used by the installer. No SSH or external API.
func TestCDNSiteRecoveryPostgres(t *testing.T) {
	for _, reason := range []string{"lost_lease", "succeeded", "after_step", "failed", "not_queued"} {
		t.Run(reason, func(t *testing.T) {
			db, exec := abuseTestDB(t)
			for _, table := range strings.Fields("node_install_recipes node_install_steps node_domains node_ips node_current_status remnawave_connections agent_enrollment_tokens decoy_site_deployments decoy_site_templates") {
				exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
			}
			var created atomic.Int32
			remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/nodes", "GET /api/hosts":
					fmt.Fprint(w, `{"response":[]}`)
				case "GET /api/internal-squads":
					fmt.Fprint(w, `{"response":{"internalSquads":[]}}`)
				case "GET /api/config-profiles/profile":
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"name": primaryName, "uuid": "profile", "config": starterConfig("Shadowsocks_1234"), "inbounds": []map[string]any{{"tag": "Shadowsocks_1234", "uuid": "in", "port": 1234, "type": "shadowsocks"}}}})
				case "GET /api/keygen":
					fmt.Fprint(w, `{"response":{"secretKey":"only-for-install-fixture"}}`)
				case "POST /api/nodes":
					created.Add(1)
					w.WriteHeader(201)
					fmt.Fprint(w, `{"response":{"uuid":"registered","port":2222,"address":"1.2.3.4"}}`)
				case "GET /api/nodes/registered":
					fmt.Fprint(w, `{"response":{"uuid":"registered","port":2222,"address":"1.2.3.4","isConnected":true}}`)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer remote.Close()
			ctx := t.Context()
			api := NewAPIPlane(db, NewAgentPlane(db, nil))
			api.StartNodeInstalls(ctx, "https://panel.example.org", "146", strings.Repeat("a", 40))
			api.install.lookup = func(context.Context, string) ([]string, error) { return []string{"1.2.3.4"}, nil }
			api.install.rw = remote.Client()
			op := &Operator{Username: "admin", Permissions: []string{"nodes.edit", "selfsteal.manage"}}
			q := setupRequest{Mode: "create_new", Primary: true, UFW: true, Profile: "profile", Inbounds: []string{"in"}, Conn: "c", Name: "Node", Domain: "origin.example.org", CDN: "edge.example.org", CDNSite: "huelab", NodePort: 2222, Cert: "auto_issue", setupSSH: setupSSH{IP: "1.2.3.4", Port: 22}}
			j := &setupJob{api: api, op: op, q: q, project: "p", agent: "a", node: "n", recipe: "r"}
			exec(fmt.Sprintf(`INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted) VALUES('c','p','test','%s/api','remna-test');
 UPDATE nodes SET domain='origin.example.org',ip='1.2.3.4',node_port=2222,connection_id='c',config_profile_uuid='profile',traffic_status='standby',domain_config_json='%s',cert_not_after=now()+interval '30 days' WHERE id='n';
 UPDATE agents SET capabilities_json='{"can_site_install":true,"can_site_cdn":true}' WHERE id='a';
 INSERT INTO agent_enrollment_tokens(id,node_id,token_hash,token_prefix,expires_at,created_by,role,token_kind,project_id,used_by_agent,used_at) VALUES('r','n','test','t',now(),'admin','node','single','p','a',now());
 INSERT INTO decoy_site_templates(id,slug,name)VALUES('h','huelab','HueLab')`, remote.URL, j.domainConfig()))
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err = j.recordSetup(ctx, tx, "native_ssh"); err != nil {
				tx.Rollback()
				t.Fatal(err)
			}
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
			exec(`UPDATE node_install_steps SET status=CASE WHEN type='cdn.site' THEN 'running' WHEN type LIKE 'remna%' THEN 'pending' ELSE 'success' END,started_at=now()`)
			find := func(kind string) string {
				t.Helper()
				var id string
				for i := 0; i < 200; i++ {
					if db.QueryRow(`SELECT id FROM agent_tasks WHERE kind=$1 AND status='pending'`, kind).Scan(&id) == nil {
						return id
					}
					time.Sleep(20 * time.Millisecond)
				}
				var why string
				db.QueryRow("SELECT coalesce(error,status) FROM node_install_recipes WHERE id='r'").Scan(&why)
				t.Fatal("no pending", kind, why)
				return ""
			}
			finish := func(id string) {
				t.Helper()
				tx, e := db.BeginTx(ctx, nil)
				if e != nil {
					t.Fatal(e)
				}
				defer tx.Rollback()
				var raw string
				e = tx.QueryRow(`UPDATE agent_tasks SET agent_id='a',status='succeeded',finished_at=now(),result_json=jsonb_build_object('cdn_site',true,'active_version',payload_json->>'version','slug','huelab','deployment_id',payload_json->>'deployment_id','deployed_path','/var/lib/axottle/decoy-sites/huelab/current') WHERE id=$1 RETURNING result_json::text`, id).Scan(&raw)
				if e != nil {
					t.Fatal(e)
				}
				if e = finishSite(ctx, tx, "n", id, "succeeded", raw); e != nil {
					t.Fatal(e)
				}
				if e = tx.Commit(); e != nil {
					t.Fatal(e)
				}
				api.agents.notifyTaskDone(id)
			}
			var site string
			if reason != "not_queued" {
				work, stop := context.WithCancel(ctx)
				done := make(chan error, 1)
				go func() { done <- j.setupCDNSite(work) }()
				site = find("decoy.install")
				stop()
				if err = <-done; err == nil {
					t.Fatal("interruption went unnoticed")
				}
				if reason == "succeeded" || reason == "after_step" {
					finish(site)
				}
				if reason == "after_step" {
					exec(`UPDATE node_install_steps SET status='success',finished_at=now() WHERE recipe_id='r' AND type='cdn.site'`)
				}
				if reason == "failed" {
					exec(`UPDATE agent_tasks SET status='failed',agent_id='a',finished_at=now(); UPDATE decoy_site_deployments SET deploy_status='failed'`)
				}
				if reason == "lost_lease" {
					exec(`UPDATE agent_tasks SET status='leased',agent_id='a',created_at=now()-interval '301 seconds',lease_expires_at=now()-interval '1 second'`)
				}
			}
			exec(`UPDATE node_install_recipes SET updated_at=now()-interval '20 minutes' WHERE id='r'`)
			api.expireInstalls(ctx)
			rows, err := api.resumeCandidates(ctx, "p")
			if err != nil || len(rows) != 1 {
				t.Fatalf("missing resume candidate %d %v", len(rows), err)
			}
			resume := func(actor *Operator, want int) {
				t.Helper()
				w := httptest.NewRecorder()
				req := httptest.NewRequest("POST", "/resume", strings.NewReader(fmt.Sprintf(`{"recipe_id":"r","failed_task_id":%q}`, rows[0].Task)))
				api.resumeInstall(w, req, actor, "p")
				if w.Code != want {
					t.Fatalf("resume got %d want %d %s", w.Code, want, w.Body)
				}
			}
			resume(&Operator{Username: "viewer"}, 403)
			exec(`UPDATE nodes SET domain='other.example.org' WHERE id='n'`)
			resume(op, 409)
			exec(`UPDATE nodes SET domain='origin.example.org' WHERE id='n'`)
			resume(op, 202)
			resume(op, 409)
			switch reason {
			case "lost_lease":
				finish(site)
			case "failed", "not_queued":
				finish(find("decoy.install"))
			}
			id := find("remnanode.install")
			exec(`UPDATE agent_tasks SET status='succeeded',agent_id='a',result_json='{"container_up":true}',finished_at=now() WHERE kind='remnanode.install'`)
			api.agents.notifyTaskDone(id)
			var status, msg string
			for i := 0; i < 300; i++ {
				if err := db.QueryRow("SELECT status,coalesce(error,'') FROM node_install_recipes WHERE id='r'").Scan(&status, &msg); err != nil {
					t.Fatal(err)
				}
				if status != "running" {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			if status != "success" || created.Load() != 1 {
				t.Fatal(status, msg, created.Load())
			}
			want := api.expectedSite(ctx, "p", "n", "origin.example.org")
			if want == "" || api.expectedSite(ctx, "other", "n", "origin.example.org") != "" {
				t.Fatal("published page must be bound to the owning project")
			}
			if pageResult(want, []byte("CDN origin is ready"), nil).Status != "mismatch" {
				t.Fatal("technical page accepted")
			}
			exec(`UPDATE decoy_site_deployments SET metadata_json=metadata_json-'native_index_sha256'`)
			if api.expectedSite(ctx, "p", "n", "origin.example.org") != "" {
				t.Fatal("missing digest silently accepted")
			}
			var count int
			if err := db.QueryRow("SELECT count(*) FROM agent_tasks").Scan(&count); err != nil || count != map[bool]int{true: 3, false: 2}[reason == "failed"] {
				t.Fatal("unexpected tasks", count, err)
			}
		})
	}
}
