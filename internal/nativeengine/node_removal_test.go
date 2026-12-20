package nativeengine

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNodeRemovalPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("node_install_recipes node_config_contributions connection_bundles connection_bundle_nodes flow_graphs flow_blocks node_groups node_group_members core_tcp_relays haproxy_park_resources subscription_page_instances franchise_services agent_enrollment_tokens admins admin_projects admin_totp sessions remnawave_connections remnawave_hosts_snapshot remnawave_nodes_snapshot") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	const uuid = "c0000000-0000-4000-abcd-000000000001"
	var state atomic.Value
	state.Store("disabled")
	var deletes atomic.Int32
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer remna-test" {
			t.Error("wrong credentials")
			w.WriteHeader(403)
			return
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/nodes":
			mode := state.Load().(string)
			if mode == "gone" {
				fmt.Fprint(w, `{"response":[]}`)
				return
			}
			address := "origin.example.org"
			if mode == "moved" {
				address = "other.example.org"
			}
			fmt.Fprintf(w, `{"response":[{"uuid":%q,"name":"Old","address":%q,"isDisabled":%t,"isConnected":false,"isConnecting":%t,"configProfile":{"activeConfigProfileUuid":"profile"}}]}`, uuid, address, mode != "active", mode == "connecting")
			if mode == "queued" {
				state.Store("gone")
			}
		case r.Method == "DELETE" && r.URL.Path == "/api/nodes/"+uuid:
			deletes.Add(1)
			if state.Load() == "denied" {
				w.WriteHeader(403)
				return
			}
			state.Store("queued")
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer remote.Close()
	exec(fmt.Sprintf(`INSERT INTO admins(id,username,permissions)VALUES('admin','admin','["*"]');
 INSERT INTO sessions(id,admin_id,token_hash,expires_at)VALUES('s','admin','%x',now()+interval '1 hour');
 INSERT INTO admin_projects(admin_id,project_id)VALUES('admin','p');
 INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted)VALUES('c','p','test','%s/api','remna-test');
 INSERT INTO nodes(id,project_id,name,ip,domain,status,connection_id,remnawave_node_id) VALUES('old','p','Old','origin.example.org','origin.example.org','imported','c','%s');
 INSERT INTO nodes(id,project_id,name,ip,domain,status) VALUES('new','p','New','192.0.2.2','origin.example.org','active');
 INSERT INTO remnawave_hosts_snapshot(id,connection_id,remnawave_host_id,name,raw_json)VALUES('h','c','host','Host','{"inbound":{"configProfileUuid":"profile"}}');
 INSERT INTO remnawave_nodes_snapshot(id,connection_id,remnawave_node_id,name,status) VALUES('o','c','%s','Old','disabled');
 INSERT INTO agent_enrollment_tokens(id,token_hash,token_prefix,node_id,expires_at)VALUES('t','hash','pre','n',now()+interval '1 day');`, sha256.Sum256([]byte("remove-test")), remote.URL, uuid, uuid))
	a := NewAPIPlane(db, NewAgentPlane(db, nil))
	a.install = &nodeInstaller{rw: remote.Client()}
	project := "p"
	call := func(method, path string, body any, code int) nodeRemoval {
		t.Helper()
		wire, _ := json.Marshal(body)
		req := httptest.NewRequest(method, "/api/v1/nodes/"+path, bytes.NewReader(wire))
		req.Header.Set(nativeSessionHeader, "remove-test")
		req.Header.Set("X-Axottle-Project", project)
		w := httptest.NewRecorder()
		if !a.Handle(w, req) || w.Code != code {
			t.Fatalf("%s %s: %d want %d %.240s", method, path, w.Code, code, w.Body.String())
		}
		var n nodeRemoval
		if method == "GET" && code == 200 && json.Unmarshal(w.Body.Bytes(), &n) != nil {
			t.Fatal("invalid preview")
		}
		return n
	}
	check := func(sql string) {
		t.Helper()
		var ok bool
		if err := db.QueryRow(sql).Scan(&ok); err != nil || !ok {
			t.Fatalf("expected %s: %v", sql, err)
		}
	}
	const both = "old?remnawave=true"
	confirm := removalConfirmation{"Old", "origin.example.org", uuid, "Old", "origin.example.org"}
	project = "other"
	call("DELETE", both, confirm, 403)
	project = "p"
	exec(`UPDATE admins SET permissions='["nodes.view","nodes.delete"]'`)
	call("DELETE", both, confirm, 403)
	exec(`UPDATE admins SET permissions='["*"]'`)
	n := call("GET", "old/removal", nil, 200)
	if n.ProfileHosts != 1 || n.RemoteBlocker != "" || n.RemoteID != uuid || len(n.Blockers) != 0 {
		t.Fatalf("preview %+v", n)
	}
	call("DELETE", both, nil, 400)
	call("DELETE", "old?remnawave=typo", confirm, 400)
	wrong := confirm
	wrong.RemoteID = "c0000000-0000-4000-abcd-000000000002"
	call("DELETE", both, wrong, 409)
	wrong = confirm
	wrong.Name = "New"
	call("DELETE", both, wrong, 409)
	for _, mode := range []string{"active", "connecting", "moved", "gone"} {
		state.Store(mode)
		call("DELETE", both, confirm, 409)
	}
	state.Store("disabled")
	exec(`INSERT INTO node_group_members(node_id,group_id) VALUES('old','pool')`)
	call("DELETE", both, confirm, 409)
	exec(`DELETE FROM node_group_members;INSERT INTO connection_bundles(id,project_id,name,status,work_state,draft_version_id)VALUES('f','p','Flow','applied','applied','v');
 INSERT INTO flow_graphs(id,bundle_id,version_id) VALUES('g','f','v');
 INSERT INTO flow_blocks(id,bundle_id,graph_id,type,data_json) VALUES('b','f','g','entry_node','{"assigned_node_ids":["old"]}')`)
	call("DELETE", both, confirm, 409)
	exec(`DELETE FROM flow_blocks;UPDATE remnawave_hosts_snapshot SET node_ref='` + uuid + `'`)
	call("DELETE", both, confirm, 409)
	exec(`UPDATE remnawave_hosts_snapshot SET node_ref=''`)
	if deletes.Load() != 0 {
		t.Fatal("premature DELETE")
	}
	state.Store("denied")
	call("DELETE", both, confirm, 502)
	check(`SELECT status='imported' FROM nodes WHERE id='old'`)
	state.Store("disabled")
	call("DELETE", both, confirm, 200)
	check(`SELECT status='removed' AND remnawave_deleted_at IS NOT NULL FROM nodes WHERE id='old'`)
	check(`SELECT EXISTS(SELECT FROM remnawave_hosts_snapshot) AND NOT EXISTS(SELECT FROM remnawave_nodes_snapshot)`)
	call("DELETE", both, confirm, 404)
	check(`SELECT status='active' FROM nodes WHERE id='new'`)
	local := removalConfirmation{Name: "New", Address: "192.0.2.2"}
	call("DELETE", "new?remnawave=true", local, 409)
	call("DELETE", "new?remnawave=false", local, 200)
	check(`SELECT NOT EXISTS(SELECT FROM nodes WHERE domain='origin.example.org' AND status<>'removed')`)
	confirmNode := removalConfirmation{Name: "Node", Address: "192.0.2.1"}
	exec(`INSERT INTO agent_tasks(id,node_id,kind,status,lease_expires_at)
 VALUES('running','n','remnanode.install','running',now()+interval '10 minutes')`)
	call("DELETE", "n?remnawave=false", confirmNode, 409)
	exec("UPDATE agent_tasks SET lease_expires_at=now()-interval '1 minute' WHERE id='running'")
	call("DELETE", "n?remnawave=false", confirmNode, 200)
	check(`SELECT status='canceled' AND error_message<>'' AND lease_expires_at IS NULL FROM agent_tasks WHERE id='running'`)
	check(`SELECT revoked_at IS NOT NULL FROM agent_enrollment_tokens WHERE id='t'`)
	check(`SELECT auth_token_hash='' AND status='offline' FROM agents WHERE id='a'`)
	if deletes.Load() != 2 {
		t.Fatal("incorrect number of remote mutations")
	}
}

// Simulate cards imported from versions that only set the removed status.
func TestRemovedNodeTasksPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("node_install_recipes node_install_steps agent_enrollment_tokens") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	const invitation = "axe_test_legacy_invitation_1234567890"
	exec(fmt.Sprintf(`UPDATE nodes SET status='removed' WHERE id='n';
 INSERT INTO nodes(id,project_id,name,ip,status) VALUES('next','p','Node','192.0.2.2','active');
 INSERT INTO agent_enrollment_tokens(id,token_hash,token_prefix,node_id,expires_at)VALUES('token','%x','pre','n',now()+interval '1 day');
 INSERT INTO agent_tasks(id,node_id,kind,status,updated_at,lease_expires_at) VALUES
 ('old','n','remnanode.install','running',now()-interval '2 hours',NULL),
 ('queue','n','relay.inspect','pending',now(),NULL),
 ('lease','n','relay.inspect','leased',now()-interval '2 hours',now()-interval '1 hour'),
 ('live','n','relay.inspect','leased',now()-interval '1 hour',now()+interval '1 hour'),
 ('fresh','n','relay.inspect','running',now(),NULL),
 ('complete','n','relay.inspect','succeeded',now(),NULL),
 ('other','next','relay.inspect','pending',now(),NULL)`, sha256.Sum256([]byte(invitation))))
	ctx := t.Context()
	p := NewAgentPlane(db, nil)
	a := NewAPIPlane(db, p)
	ident := AgentIdentity{ID: "a", NodeID: "n", Role: "node", credentialHash: "hash", VerifiedAt: time.Now()}
	if task, err := p.leaseNextTask(ctx, ident, ""); err != nil || task != nil {
		t.Fatalf("leased removed node task %v, %v", task, err)
	}
	req := httptest.NewRequest("POST", "/agent/v1/enroll", strings.NewReader(`{"enrollment_token":"`+invitation+`"}`))
	w := httptest.NewRecorder()
	p.handleEnroll(w, req)
	if w.Code != http.StatusConflict {
		t.Fatal("removed target", w.Code)
	}
	const token = "test-cached-removed-agent"
	p.authCache[sha256.Sum256([]byte(token))] = ident
	late := func() {
		t.Helper()
		req := httptest.NewRequest("POST", "/agent/v1/tasks/old/result", strings.NewReader(`{"status":"succeeded"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		p.handleTaskResult(w, req, "old")
		if w.Code != http.StatusGone {
			t.Fatal("late result", w.Code)
		}
	}
	late()
	a.expireInstalls(ctx)
	a.expireInstalls(ctx)
	late()
	var got string
	if err := db.QueryRow(`SELECT string_agg(id,',' ORDER BY id) FROM agent_tasks WHERE status='canceled'
 AND finished_at IS NOT NULL AND lease_expires_at IS NULL AND error_message LIKE 'Нода удалена%'`).Scan(&got); err != nil || got != "lease,old,queue" {
		t.Fatal("canceled", got, err)
	}
	if err := db.QueryRow(`SELECT string_agg(id||':'||status,',' ORDER BY id) FROM agent_tasks WHERE status<>'canceled'`).Scan(&got); err != nil || got != "complete:succeeded,fresh:running,live:leased,other:pending" {
		t.Fatal("unexpected survivors", got, err)
	}
}
