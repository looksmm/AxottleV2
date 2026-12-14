package nativeengine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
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
