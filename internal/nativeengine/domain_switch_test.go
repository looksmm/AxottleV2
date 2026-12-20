package nativeengine

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDomainSwitchPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("node_domains node_config_contributions decoy_site_deployments admins admin_projects admin_totp sessions") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(fmt.Sprintf(`INSERT INTO admins(id,username,permissions)VALUES('admin','admin','["nodes.operate","nodes.edit","selfsteal.manage"]');
 INSERT INTO sessions(id,admin_id,token_hash,expires_at)VALUES('s','admin','%x',now()+interval '1 hour');
 INSERT INTO admin_projects(admin_id,project_id)VALUES('admin','p');
 UPDATE nodes SET domain='old.example.org',ip='5.6.7.8';
 INSERT INTO node_domains(id,node_id,domain,managed,dns_ready,dns_mode) VALUES ('old','n','old.example.org',true,true,'manual'),('new','n','new.example.org',true,true,'manual');
 INSERT INTO decoy_site_deployments(id,node_id,template_id,domain,deploy_status,web_server,metadata_json)VALUES('site','n','i','old.example.org','deployed','nginx','{"active_version":"v1"}');
 CREATE TRIGGER primary_domain_certificate_switch BEFORE UPDATE OF domain ON nodes FOR EACH ROW EXECUTE FUNCTION public.switch_primary_domain_certificate();
 CREATE TRIGGER primary_node_domain_sync AFTER UPDATE OF domain ON nodes FOR EACH ROW EXECUTE FUNCTION public.sync_primary_node_domain();`, sha256.Sum256([]byte("domain-test"))))
	agents := NewAgentPlane(db, nil)
	const token = "test-domain-agent"
	agents.authCache[sha256.Sum256([]byte(token))] = AgentIdentity{ID: "a", NodeID: "n", Role: "node", credentialHash: "hash", VerifiedAt: time.Now()}
	api := NewAPIPlane(db, agents)
	call := func(method, path string) int {
		req := httptest.NewRequest(method, "/api/v1/nodes/n/domains/"+path, nil)
		req.Header.Set(nativeSessionHeader, "domain-test")
		req.Header.Set("X-Axottle-Project", "p")
		w := httptest.NewRecorder()
		if !api.Handle(w, req) {
			t.Error("unhandled", path)
		}
		return w.Code
	}
	if call("POST", "new/activate") != 409 {
		t.Fatal("additional domain displaced primary")
	}
	exec(`INSERT INTO node_config_contributions(id,node_id,bundle_id,version_id,profile_role)VALUES('c','n','b','v','entry')`)
	if call("DELETE", "old") != 409 {
		t.Fatal("removed active primary")
	}
	exec("UPDATE node_config_contributions SET status='superseded'")
	if call("DELETE", "old") != 200 {
		t.Fatal("failed to remove old domain")
	}
	exec(`UPDATE admins SET permissions='["nodes.operate","nodes.edit"]'`)
	if call("POST", "new/activate") != 409 {
		t.Fatal("missing permission")
	}
	exec(`UPDATE admins SET permissions='["nodes.operate","nodes.edit","selfsteal.manage"]'`)
	for _, version := range []string{"wrong", "v1"} {
		ch := make(chan int, 1)
		go func() { ch <- call("POST", "new/activate") }()
		var id string
		var q domainSwitch
		var payload []byte
		for i := 0; i < 60; i++ {
			if db.QueryRow(`SELECT id,payload_json FROM agent_tasks WHERE kind='webserver.config' AND status='pending'`).Scan(&id, &payload) == nil {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if id == "" || json.Unmarshal(payload, &q) != nil || q.Agent != "a" || q.Domain != "new.example.org" || q.Deployment != "site" || q.From != "old.example.org" || q.Version != "v1" {
			t.Fatal("bad queue", id, q)
		}
		if call("DELETE", "new") != 409 {
			t.Fatal("removed pending domain")
		}
		result := fmt.Sprintf(`{"status":"succeeded","result":{"applied":true,"valid":true,"domain":"new.example.org","deployment":"site","version":"%s","issuer":"valid","expires_at":"%s"}}`, version, time.Now().Add(60*24*time.Hour).UTC().Format(time.RFC3339))
		req := httptest.NewRequest("POST", "/agent/v1/tasks/"+id+"/result", strings.NewReader(result))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		agents.handleTaskResult(w, req, id)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		code := <-ch
		want, status := "old.example.org", 502
		if version == "v1" {
			want, status = "new.example.org", 200
		}
		var n, d string
		if e := db.QueryRow("SELECT n.domain,d.domain FROM nodes n JOIN decoy_site_deployments d ON d.node_id=n.id WHERE n.id='n'").Scan(&n, &d); e != nil || code != status || n != want || d != want {
			t.Fatal(e, code, n, d)
		}
	}
	var synced bool
	if e := db.QueryRow(`SELECT d.cert_not_after=n.cert_not_after AND d.cert_mode='auto_issue' AND n.cert_dns_names=ARRAY[d.domain] AND d.cert_issuer='valid' FROM node_domains d JOIN nodes n ON d.node_id=n.id WHERE d.id='new'`).Scan(&synced); e != nil || !synced {
		t.Fatal(e, synced)
	}
}
