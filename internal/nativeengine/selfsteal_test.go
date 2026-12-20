package nativeengine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSiteWizardPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("node_domains node_ips decoy_site_deployments decoy_site_templates admins admin_projects admin_totp sessions") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(fmt.Sprintf(`INSERT INTO admins(id,username,permissions)VALUES('admin','admin','["nodes.operate","selfsteal.view","selfsteal.manage"]');
 INSERT INTO sessions(id,admin_id,token_hash,expires_at)VALUES('s','admin','%x',now()+interval '1 hour');
 INSERT INTO admin_projects(admin_id,project_id)VALUES('admin','p');
 UPDATE nodes SET domain='site.example.org',ip='5.6.7.8',cert_not_after=now()+interval '40 days';
 UPDATE agents SET capabilities_json='{"can_site_install":true,"can_site_local_tls":true}';
 INSERT INTO decoy_site_templates(id,slug,name)VALUES('i','inkdown','Inkdown'),('empty','old','Old')`, sha256.Sum256([]byte("setup-test"))))
	a := NewAPIPlane(db, NewAgentPlane(db, nil))
	ctx := t.Context()
	addresses := []string{"5.6.7.8"}
	a.install = &nodeInstaller{lookup: func(c context.Context, host string) ([]string, error) {
		if _, ok := c.Deadline(); !ok || host != "site.example.org." {
			return nil, errors.New("invalid lookup")
		}
		return addresses, nil
	}}
	request := func(method, body string, want int) map[string]any {
		req := httptest.NewRequest(method, "/api/v1/nodes/n/selfsteal", strings.NewReader(body))
		req.Header.Set(nativeSessionHeader, "setup-test")
		req.Header.Set("X-Axottle-Project", "p")
		w := httptest.NewRecorder()
		if !a.Handle(w, req) || w.Code != want {
			t.Errorf("%s: %d %q", method, w.Code, w.Body.String())
			return nil
		}
		var data map[string]any
		if e := json.Unmarshal(w.Body.Bytes(), &data); e != nil {
			t.Error(e)
		}
		return data
	}
	state := request("GET", "", 200)
	ready, ok := state["validation"].(map[string]any)
	if !ok || ready["can_enable"] != true || state["deployment"] != nil {
		t.Fatal(state)
	}
	addresses = append(addresses, "2606:4700:4700::1111")
	request("POST", `{"template_id":"i"}`, 409)
	addresses = addresses[:1]
	request("POST", `{"template_id":"i","domain":"other.org"}`, 400)
	request("POST", `{"template_id":"empty"}`, 409)
	v, e := a.siteReadiness(ctx, "n")
	if e != nil {
		t.Fatal(e)
	}
	done := make(chan map[string]any, 1)
	go func() { done <- request("POST", `{"template_id":"i"}`, 200) }()
	var task, id, version string
	for i := 0; i < 80; i++ {
		e = db.QueryRow(`SELECT id,payload_json->>'deployment_id',payload_json->>'version' FROM agent_tasks WHERE kind='decoy.install' AND payload_json->>'axottle_expected_agent_id'='a' AND length(payload_json#>>'{files,index.html}')>500 AND payload_json->>'local_tls'='true'`).Scan(&task, &id, &version)
		if e == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.scheduleSite(ctx, v, "i", "admin"); !errors.Is(e, errSiteBusy) {
		t.Fatal(e)
	}
	ack := func(task, raw string) {
		tx, e := db.Begin()
		if e != nil {
			t.Fatal(e)
		}
		defer tx.Rollback()
		if _, e = tx.Exec("UPDATE agent_tasks SET agent_id='a',status='succeeded',result_json=$2::jsonb WHERE id=$1", task, raw); e != nil {
			t.Fatal(e)
		}
		if e = finishSite(ctx, tx, "n", task, "succeeded", raw); e != nil {
			t.Fatal(e)
		}
		if e = tx.Commit(); e != nil {
			t.Fatal(e)
		}
	}
	ack(task, fmt.Sprintf(`{"deployment_id":"%s","slug":"inkdown","deployed_path":"/var/lib/axottle/decoy-sites/inkdown/current","active_version":"%s","local_tls":true}`, id, version))
	if result := <-done; result["ok"] != true {
		t.Fatal(result)
	}
	dep := request("GET", "", 200)["deployment"].(map[string]any)
	if dep["deploy_status"] != "deployed" || dep["template"].(map[string]any)["name"] != "Inkdown" {
		t.Fatal(dep)
	}
	task, e = a.scheduleSite(ctx, v, "i", "admin")
	if e != nil {
		t.Fatal(e)
	}
	ack(task, "{}")
	dep = request("GET", "", 200)["deployment"].(map[string]any)
	if dep["deploy_status"] != "failed" || dep["metadata"].(map[string]any)["active_version"] != version {
		t.Fatal(dep)
	}
	exec("UPDATE agents SET last_heartbeat_at=now()-interval '10 minutes'; UPDATE nodes SET cert_not_after=now()-interval '1 day'")
	v, e = a.siteReadiness(ctx, "n")
	if e != nil || v.Online || v.TLS || v.CanEnable {
		t.Fatal(e, v)
	}
}

func TestSiteRemovalPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("node_domains node_ips decoy_site_deployments decoy_site_templates admins admin_projects admin_totp sessions") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(fmt.Sprintf(`INSERT INTO admins(id,username,permissions)VALUES('admin','admin','["nodes.operate"]');
 INSERT INTO sessions(id,admin_id,token_hash,expires_at)VALUES('s','admin','%x',now()+interval '1 hour');
 INSERT INTO admin_projects(admin_id,project_id)VALUES('admin','p');
 UPDATE nodes SET domain='site.example.org',ip='5.6.7.8';
 INSERT INTO decoy_site_templates(id,slug,name)VALUES('i','inkdown','Inkdown');
 INSERT INTO decoy_site_deployments(id,node_id,template_id,domain,deploy_status,metadata_json)VALUES('site','n','i','site.example.org','deployed','{"last_task_id":"previous","last_task_status":"succeeded","local_tls":true}')`, sha256.Sum256([]byte("remove-test"))))
	agents := NewAgentPlane(db, nil)
	const token = "test-agent-for-removal"
	agents.authCache[sha256.Sum256([]byte(token))] = AgentIdentity{ID: "a", NodeID: "n", Role: "node", credentialHash: "hash", VerifiedAt: time.Now()}
	api := NewAPIPlane(db, agents)
	request := func(project string, want int) map[string]any {
		req := httptest.NewRequest("DELETE", "/api/v1/decoy/deployments/site", nil)
		req.Header.Set(nativeSessionHeader, "remove-test")
		req.Header.Set("X-Axottle-Project", project)
		w := httptest.NewRecorder()
		if !api.Handle(w, req) || w.Code != want {
			t.Errorf("%s: %d %q wanted %d", project, w.Code, w.Body.String(), want)
		}
		var data map[string]any
		if e := json.Unmarshal(w.Body.Bytes(), &data); e != nil {
			t.Error(e)
		}
		return data
	}
	request("p", 403)
	exec(`UPDATE admins SET permissions='["nodes.operate","selfsteal.manage"]'`)
	request("other", 403)
	exec(`ALTER TABLE agent_tasks ADD CHECK(kind<>'decoy.remove')`)
	request("p", 503)
	exec(`ALTER TABLE agent_tasks DROP CONSTRAINT agent_tasks_kind_check`)
	ctx := t.Context()
	expectSite := func(present bool) {
		deps, err := api.siteDeployments(ctx, "p", "n")
		if err != nil || (present && len(deps) != 1) || (!present && len(deps) != 0) {
			t.Fatal(err, deps)
		}
		if present && (deps[0]["deploy_status"] != "deployed" || deps[0]["metadata"].(map[string]any)["last_task_id"] != "previous") {
			t.Fatal(deps)
		}
	}
	expectSite(true)
	const receipt = `{"status":"succeeded","result":{"deployment_id":"site","slug":"inkdown","deployed_path":"/var/lib/axottle/decoy-sites/inkdown/current","removed":true}}`
	for _, tc := range []struct {
		status int
		body   string
	}{
		{409, `{"status":"failed","error_message":"` + removalDenied + `"}`},
		{502, strings.Replace(receipt, "inkdown", "different", 1)},
		{502, strings.Replace(receipt, `,"removed":true`, "", 1)},
		{200, receipt},
	} {
		done := make(chan map[string]any, 1)
		go func() { done <- request("p", tc.status) }()
		var id string
		for i := 0; i < 80; i++ {
			if db.QueryRow(`SELECT id FROM agent_tasks WHERE kind='decoy.remove' AND status='pending' AND node_id='n' AND payload_json='{"slug":"inkdown","deployment_id":"site","axottle_expected_agent_id":"a"}'::jsonb`).Scan(&id) == nil {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if id == "" {
			t.Fatal("no targeted task")
		}
		request("p", 409)
		v := siteReadiness{Node: "n", IP: "5.6.7.8", Domain: "site.example.org", CanEnable: true, agent: "a", project: "p"}
		if _, err := api.scheduleSite(ctx, v, "i", "admin"); !errors.Is(err, errSiteBusy) {
			t.Fatal(err)
		}
		ack := func(code int) {
			req := httptest.NewRequest("POST", "/agent/v1/tasks/"+id+"/result", strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			agents.handleTaskResult(w, req, id)
			if w.Code != code {
				t.Fatal(w.Code, w.Body.String())
			}
		}
		if tc.status == 200 {
			exec(`CREATE FUNCTION refuse_site_delete() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RAISE EXCEPTION 'fixture failure';END$$;
 CREATE TRIGGER refuse_delete BEFORE DELETE ON decoy_site_deployments FOR EACH ROW EXECUTE FUNCTION refuse_site_delete()`)
			ack(503)
			expectSite(true)
			exec("DROP TRIGGER refuse_delete ON decoy_site_deployments")
		}
		ack(200)
		result := <-done
		if result["task_id"] != id || tc.status == 409 && !strings.Contains(fmt.Sprint(result["error"]), "allow_remove") {
			t.Fatal(result)
		}
		expectSite(tc.status != 200)
		ack(410)
	}
}

func TestSiteHTTPSWizardOwnership(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("node_install_recipes node_install_steps agent_enrollment_tokens") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(`UPDATE nodes SET ip='1.2.3.4',domain='site.example',node_port=3000;
 INSERT INTO agent_enrollment_tokens(id,node_id,project_id,token_hash,token_prefix,used_by_agent,expires_at) VALUES('install','n','p','hash','token','a',now());
 INSERT INTO node_install_recipes(id,node_id,mode,status,params) VALUES('install','n','native_ssh','success','{"setup_ufw":true,"ip":"1.2.3.4","node_port":3000}');
 INSERT INTO node_install_steps(id,recipe_id,step_order,type,title,status,started_at,finished_at) VALUES('step','install',1,'ufw.bootstrap','setup','success',now()-interval '2 minutes',now());
 INSERT INTO agent_tasks(id,node_id,agent_id,kind,status,created_by,created_at,payload_json,result_json) VALUES('setup','n','a','ufw.bootstrap','succeeded','axottle-install',now()-interval '1 minute','{"axottle_expected_agent_id":"a","https":false,"ssh_port":22}','{"active":true,"changed":true}')`)
	a := NewAPIPlane(db, NewAgentPlane(db, nil))
	op := &Operator{Permissions: []string{"nodes.view", "nodes.operate", "selfsteal.manage", "security.manage"}}
	v := siteReadiness{Node: "n", Domain: "site.example", IP: "1.2.3.4", CanEnable: true, Online: true, agent: "a", project: "p"}
	allowed := func(who *Operator, site siteReadiness) bool { return a.canPublishSiteHTTPS(t.Context(), who, site) }
	if !allowed(op, v) {
		t.Fatal("missing verified wizard registration")
	}
	if allowed(&Operator{Permissions: op.Permissions[:3]}, v) {
		t.Fatal("missing security privileges")
	}
	for _, edit := range []func(*siteReadiness){
		func(x *siteReadiness) { x.agent = "other" }, func(x *siteReadiness) { x.project = "foreign" },
		func(x *siteReadiness) { x.IP = "1.2.3.5" }, func(x *siteReadiness) { x.LocalTLS = true },
	} {
		x := v
		edit(&x)
		if allowed(op, x) {
			t.Fatal("accepted changed ownership")
		}
	}
	exec(`UPDATE agent_tasks SET result_json='{"active":true,"existing":true}' WHERE id='setup'`)
	if allowed(op, v) {
		t.Fatal("adopted existing firewall")
	}
	exec(`UPDATE agent_tasks SET result_json='{"active":true,"changed":true}' WHERE id='setup';
 INSERT INTO agent_tasks(id,node_id,agent_id,kind,status,created_by,payload_json) VALUES('manual','n','a','ufw.delete_rule','succeeded','operator','{}')`)
	if allowed(op, v) {
		t.Fatal("reopening a port after a rule deletion")
	}
}

func TestCDNSiteAgentAndReceiptPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("node_domains node_ips decoy_site_deployments decoy_site_templates") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	y := flowconfig.NewYandexOrigin("n", "origin.example.org", "edge.example.org")
	raw, _ := json.Marshal(map[string]any{"yandex_cdn": y})
	exec(fmt.Sprintf(`UPDATE nodes SET ip='5.6.7.8',domain='origin.example.org',cert_not_after=now()+interval '30 days',domain_config_json='%s';
 UPDATE agents SET capabilities_json='{"can_site_install":true,"can_site_local_tls":true}';
 INSERT INTO decoy_site_templates(id,slug,name)VALUES('h','huelab','HueLab')`, raw))
	a := NewAPIPlane(db, NewAgentPlane(db, nil))
	a.install = &nodeInstaller{lookup: func(context.Context, string) ([]string, error) { return []string{"5.6.7.8"}, nil }}
	ctx := t.Context()
	v, e := a.siteReadiness(ctx, "n")
	if e != nil || v.CanEnable || v.LocalTLS || v.CDN == nil {
		t.Fatal(v, e)
	}
	exec(`UPDATE agents SET capabilities_json=capabilities_json || '{"can_site_cdn":true}'::jsonb`)
	v, e = a.siteReadiness(ctx, "n")
	if e != nil || !v.CanEnable || v.LocalTLS || *v.CDN != y {
		t.Fatal(v, e)
	}
	for _, ok := range []bool{false, true} {
		task, e := a.scheduleSite(ctx, v, "h", "operator")
		if e != nil {
			t.Fatal(e)
		}
		var id, ver string
		if err := db.QueryRow(`SELECT payload_json->>'deployment_id',payload_json->>'version' FROM agent_tasks WHERE id=$1 AND payload_json->>'cdn_node_id'='n' AND payload_json#>>'{yandex_cdn,address}'='edge.example.org' AND NOT payload_json ? 'local_tls'`, task).Scan(&id, &ver); err != nil {
			t.Fatal(err)
		}
		res, _ := json.Marshal(map[string]any{"deployment_id": id, "slug": "huelab", "deployed_path": "/var/lib/axottle/decoy-sites/huelab/current", "active_version": ver, "cdn_site": ok})
		tx, e := db.Begin()
		if e != nil {
			t.Fatal(e)
		}
		defer tx.Rollback()
		if _, e = tx.Exec("UPDATE agent_tasks SET agent_id='a',status='succeeded' WHERE id=$1", task); e != nil {
			t.Fatal(e)
		}
		if e = finishSite(ctx, tx, "n", task, "succeeded", string(res)); e != nil {
			t.Fatal(e)
		}
		if e = tx.Commit(); e != nil {
			t.Fatal(e)
		}
		var deployed bool
		if err := db.QueryRow("SELECT deploy_status='deployed' FROM decoy_site_deployments WHERE id=$1", id).Scan(&deployed); err != nil || deployed != ok {
			t.Fatal(deployed, err)
		}
	}
	exec("UPDATE nodes SET domain_config_json='{}'")
	if _, err := a.scheduleSite(ctx, v, "h", "operator"); !errors.Is(err, errSiteChanged) {
		t.Fatal("stale origin", err)
	}
}
