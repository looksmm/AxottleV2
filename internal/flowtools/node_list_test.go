package flowtools

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func TestSubNodeExcludedFromFlowInventory(t *testing.T) {
	db := engineFixture(t, "nodes node_ips")
	fixtureSQL(t, db, `INSERT INTO nodes(id,project_id,name,ip,node_type,status) VALUES
 ('worker','project','Entry','192.0.2.1','worker','active'),
 ('sub','project','SUB','192.0.2.2','subscription','active')`)
	nodes, err := loadProjectNodes(t.Context(), db, "project")
	if err != nil || len(nodes) != 1 || nodes["worker"].ID != "worker" {
		t.Fatalf("unexpected VPN inventory: %v %v", nodes, err)
	}
}

func TestNodeListEvidence(t *testing.T) {
	db := engineFixture(t, `nodes agents node_current_status node_metrics node_services node_groups node_group_members node_suppressions agent_tasks
 connection_bundles node_config_contributions flow_generated_resources remnawave_nodes_snapshot remnawave_connections`)
	fixtureSQL(t, db, tcprelaystore.Schema)
	fixtureSQL(t, db, `INSERT INTO projects(id,name) VALUES ('other','Other');
 INSERT INTO nodes(id,project_id,name,ip,node_type) VALUES
 ('n','project','Entry','192.0.2.1','node'),('r','project','Relay','192.0.2.2','relay'),('x','other','Outside','192.0.2.3','node');
 INSERT INTO agents(id,node_id,auth_token_hash,status,last_heartbeat_at,last_metrics_at) VALUES
 ('a','n','dummy','online',now(),now()),('b','r','dummy2','online',now(),NULL);
 UPDATE agents SET enrolled_at=now()-interval '2 hours';
 INSERT INTO node_groups(id,name,project_id) VALUES ('g','Estonia','project'),('private','Private','other');
 INSERT INTO node_group_members(group_id,node_id) VALUES ('g','n'),('private','n');
 INSERT INTO node_current_status(node_id,cpu_percent,mem_percent,disk_percent) VALUES('n',99,99,99),('r',0,0,0);
 INSERT INTO node_metrics(node_id,agent_id,ts,cpu_percent,mem_total_bytes,mem_used_bytes,disk_total_bytes,disk_used_bytes) VALUES
 ('n','previous',now(),99,1,1,1,1),('n','a',now()-interval '16 minutes',0,100,24,0,0),
 ('n','a',now()+interval '10 minutes',87,1,1,1,1);
 INSERT INTO node_services(node_id,agent_id,name,state) VALUES ('n','a','docker:remnanode','inactive');
 INSERT INTO connection_bundles(id,project_id,name,status,work_state,active_version_id) VALUES
 ('u','project','Published','draft','dirty','v'),('z','other','Private','applied','applied','vz');
 INSERT INTO node_config_contributions(id,node_id,bundle_id,version_id,profile_role,status) VALUES
 ('one','n','u','v','entry','active'),('two','n','z','vz','entry','active');
 INSERT INTO flow_generated_resources(id,bundle_id,version_id,resource_type,resource_id,metadata_json) VALUES
 ('1','u','v','host','1','{"tcp_relay_id":"r"}'),('2','u','v','profile','2','{"tcp_relay_id":"r"}'),
 ('3','z','vz','host','3','{"tcp_relay_id":"r"}'),
 ('4','u','v','host','4','{"tcp_relay_id":"n"}');
 INSERT INTO core_tcp_relays(node_id,target_id,listen_ip,port,target_ip,server_name,max_connections,state,backend,updated_at)
 VALUES('r','n','192.0.2.2',443,'192.0.2.1','n.example.org',512,'verified','nginx',now()-interval '3 minutes');
 INSERT INTO agent_tasks(id,node_id,agent_id,kind,payload_json,status,created_at,finished_at,created_by,result_json)
 VALUES('ins','r','b','relay.inspect','{"backend":"nginx"}','succeeded',now()-interval '2 minutes',now()-interval '1 minute','axottle-watch','{"verified":true}'),
 ('wrong','r','b','relay.inspect','{"backend":"systemd"}','failed',now(),now(),'axottle-watch','{}');`)
	api := nativeengine.NewAPIPlane(db, nil)
	read := func(path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		if !api.Handle(w, fixtureRequest("GET", path, "")) || w.Code != 200 {
			t.Fatalf("GET %s %d %.150s", path, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "Outside") || strings.Contains(w.Body.String(), "Private") {
			t.Fatal("cross-project disclosure")
		}
		return w.Body.String()
	}
	type row struct {
		ID        string
		Flows     []struct{ Name, Role string }
		Directory struct {
			Metrics   map[string]any
			Remnanode struct{ State string }
			Relay     struct {
				Target, Backend string
				Verified        *bool
			}
		}
	}
	query := func() map[string]row {
		t.Helper()
		var result struct{ Items []row }
		if err := json.Unmarshal([]byte(read("nodes?view=directory")), &result); err != nil {
			t.Fatal(err)
		}
		out := map[string]row{}
		for _, i := range result.Items {
			out[i.ID] = i
		}
		return out
	}
	items := query()
	n, r := items["n"], items["r"]
	if len(items) != 2 || len(n.Flows) != 1 || n.Flows[0].Name != "Published" || len(r.Flows) != 1 || r.Flows[0].Role != "relay" {
		t.Fatalf("wrong memberships: %#v", items)
	}
	if detail := read("nodes/r?view=directory"); !strings.Contains(detail, "Published") || !strings.Contains(detail, "nginx") {
		t.Fatal("missing relay detail")
	}
	if detail := read("nodes/n?view=directory"); !strings.Contains(detail, "Estonia") || !strings.Contains(detail, "Published") {
		t.Fatal("missing pool or flow")
	}
	m := n.Directory.Metrics
	if m["cpu"] != float64(0) || m["memory"] != float64(24) || m["disk"] != nil || m["measured_at"] == nil || m["received_at"] == nil || r.Directory.Metrics != nil {
		t.Fatalf("metrics %#v %#v", m, r.Directory.Metrics)
	}
	if n.Directory.Remnanode.State != "inactive" || r.Directory.Relay.Target != "Entry" || r.Directory.Relay.Verified == nil || !*r.Directory.Relay.Verified {
		t.Fatalf("services %#v %#v", n.Directory, r.Directory)
	}
	fixtureSQL(t, db, `INSERT INTO node_config_contributions(id,node_id,bundle_id,version_id,profile_role,status)
 VALUES ('three','r','u','v','exit','active'),('four','r','u','v','utility','superseded')`)
	var card row
	if err := json.Unmarshal([]byte(read("nodes/r?view=directory")), &card); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []row{query()["r"], card} {
		if len(entry.Flows) != 2 || entry.Flows[0].Role != "exit" || entry.Flows[1].Role != "relay" {
			t.Fatalf("distinct roles in published flow: %#v", entry.Flows)
		}
	}
	fixtureSQL(t, db, `UPDATE connection_bundles SET work_state='archived' WHERE id='u'`)
	if current := query(); len(current["n"].Flows) != 0 || len(current["r"].Flows) != 0 {
		t.Fatal("archived flow in directory")
	}
	fixtureSQL(t, db, `UPDATE node_metrics SET extra_json='{"cpu_missing":true,"mem_missing":true}';
 UPDATE core_tcp_relays SET updated_at=clock_timestamp();
 UPDATE connection_bundles SET work_state='dirty',active_version_id='next' WHERE id='u'`)
	items = query()
	if items["n"].Directory.Metrics["cpu"] != nil || items["n"].Directory.Metrics["memory"] != nil || len(items["r"].Flows) != 0 || len(items["n"].Flows) != 0 || items["r"].Directory.Relay.Verified != nil {
		t.Fatalf("stale revision or missing metric: %#v", items)
	}
	fixtureSQL(t, db, `UPDATE connection_bundles SET active_version_id='v' WHERE id='u';
 UPDATE admins SET permissions='["nodes.view"]'`)
	for _, path := range []string{"nodes", "nodes/n", "nodes?view=directory", "nodes/n?view=directory"} {
		s := read(path)
		if strings.Contains(s, "Published") || strings.Contains(s, "Estonia") || strings.Contains(s, `"connection_units":`) || strings.Contains(s, `"flows":`) {
			t.Fatal("missing Flow permission", path)
		}
		if !strings.Contains(s, `"in_use":true`) {
			t.Fatal("redacting Flow details changed node usage", path)
		}
	}
}
