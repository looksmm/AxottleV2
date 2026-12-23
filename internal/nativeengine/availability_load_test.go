package nativeengine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
)

type availabilityQueryCounter struct{ count int }

func (c *availabilityQueryCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.count++
	return ctx
}
func (*availabilityQueryCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Run with AXOTTLE_TEST_FLEET=1 on a disposable migrated cluster.
// Compare identical authenticated API requests, including JSON encoding.
func TestAvailabilityFleetCost(t *testing.T) {
	if os.Getenv("AXOTTLE_TEST_FLEET") != "1" {
		t.Skip("opt-in performance fixture")
	}
	f := newAgentModeFixture(t)
	for _, table := range strings.Fields("node_config_contributions connection_bundles connection_bundle_versions health_unit_status core_flow_apply_operations node_groups node_group_members external_probe_results external_probe_providers synthetic_probes connection_bundle_nodes health_incident_mutes node_services") {
		f.exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	f.exec(tcprelaystore.Schema)
	f.exec(`UPDATE admins SET permissions='["nodes.view","health.view","connection_units.view"]';
 CREATE TABLE axottle_path_history(project_id text, node_id text,source text,ts bigint,reading jsonb);
 UPDATE nodes SET domain='edge.example' WHERE id='n';
 INSERT INTO connection_bundles(id,project_id,name,status,work_state,active_version_id)VALUES('flow','p','Flow','applied','applied','v');
 INSERT INTO connection_bundle_versions(id,bundle_id,version_number,version_type,graph_snapshot_json) VALUES ('v','flow',1,'applied','{"blocks":[{"id":"block","type":"transit_node","data":{"node_group_id":"pool"}}]}');
 INSERT INTO node_groups(id,project_id,name) VALUES ('pool','p','Pool');`)
	var schema string
	if err := f.db.QueryRow("SHOW search_path").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(os.Getenv("TEST_ENGINE_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	trace := &availabilityQueryCounter{}
	cfg.Tracer = trace
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	api := NewAPIPlane(db, nil)
	for _, n := range []int{1, 100, 500} {
		f.exec(fmt.Sprintf(`INSERT INTO nodes(id,project_id,name,ip,domain,status,management_mode) SELECT 'n'||i,'p','Entry'||i,('10.0.0.1'::inet+i)::text,'entry'||i||'.example','active','axottle_managed' FROM generate_series(2,%d)i ON CONFLICT DO NOTHING;
 INSERT INTO agents(id,node_id,auth_token_hash,status,capabilities_json,last_heartbeat_at) SELECT 'a'||i,'n'||i,'hash'||i,'online','{}',now() FROM generate_series(2,%d)i ON CONFLICT DO NOTHING;
 UPDATE agents SET status='online',last_heartbeat_at=now(),last_metrics_at=now(),capabilities_json='{"can_check_availability":true}';
 INSERT INTO node_services(node_id,agent_id,name,state,ts) SELECT node_id,id,'docker:remnanode','active',now() FROM agents ON CONFLICT DO NOTHING;
 INSERT INTO node_metrics(node_id,agent_id,cpu_percent,ts) SELECT node_id,id,23,now() FROM agents;
 INSERT INTO node_group_members(node_id,group_id) SELECT id,'pool' FROM nodes WHERE project_id='p' ON CONFLICT DO NOTHING;
 INSERT INTO node_config_contributions(id,node_id,bundle_id,version_id,profile_role,status,applied_at) SELECT 'c'||id,id,'flow','v','transit','active',now()-interval '2 hours' FROM nodes WHERE project_id='p' ON CONFLICT DO NOTHING;
 INSERT INTO node_current_status(node_id,cpu_percent,services_json,updated_at) SELECT id,23,'{"docker:remnanode":"active"}',now() FROM nodes WHERE project_id='p' ON CONFLICT DO NOTHING;
 INSERT INTO system_settings(key,value_json) SELECT 'availability.v1.'||n.id,jsonb_build_object('project','p','agent',a.id,'ip',n.ip::text,'host',n.domain,'sources',(
 SELECT jsonb_object_agg('peer'||k,jsonb_build_object('total',1,'ok',1,'at',extract(epoch from now())::bigint,'code','ok')) FROM generate_series(1,12) k))
 FROM nodes n JOIN agents a ON a.node_id=n.id WHERE n.project_id='p' ON CONFLICT DO NOTHING;
 ANALYZE nodes;ANALYZE agents;ANALYZE system_settings;ANALYZE node_config_contributions;ANALYZE node_group_members;ANALYZE node_current_status;ANALYZE node_services;ANALYZE node_metrics;`, n, n))
		for _, path := range []string{"availability?node_id=n", "availability", "connection-units/analytics"} {
			var lat []time.Duration
			queries := -1
			for i := 0; i < 18; i++ {
				req := httptest.NewRequest("GET", "/api/v1/health/"+path, nil)
				req.Header.Set(nativeSessionHeader, "mode-session")
				req.Header.Set("X-Axottle-Project", "p")
				w := httptest.NewRecorder()
				trace.count = 0
				start := time.Now()
				if !api.Handle(w, req) || w.Code != 200 {
					t.Fatal(path, w.Code, w.Body.String())
				}
				if i >= 3 {
					lat = append(lat, time.Since(start))
					if queries >= 0 && queries != trace.count {
						t.Fatal("unstable query count")
					}
					queries = trace.count
				}
				var r struct {
					Names map[string]string
					Nodes []struct{ ID string }
					Flows []struct {
						Applied int `json:"applied_nodes"`
					}
				}
				if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil {
					t.Fatal(err)
				}
				if path == "connection-units/analytics" {
					if len(r.Flows) != 1 || r.Flows[0].Applied != n {
						t.Fatal(path, n, w.Body.String()[:min(200, w.Body.Len())])
					}
				} else if len(r.Names) != n || r.Names["other"] != "" || path == "availability" && len(r.Nodes) != n || path != "availability" && (len(r.Nodes) != 1 || r.Nodes[0].ID != "n") {
					t.Fatal(path, n, len(r.Names), len(r.Nodes))
				}
			}
			slices.Sort(lat)
			t.Logf("nodes=%d path=%s queries=%d median=%s", n, path, queries, lat[len(lat)/2])
		}
	}
}
