package nativeengine

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

// Keep this independent of the short-history fleet fixture. With many samples
// per node an apparently cheap LIMIT can sort the entire registration history.
func TestNodeMetricHistoryCost(t *testing.T) {
	if os.Getenv("AXOTTLE_TEST_MIXED_LOAD") != "1" {
		t.Skip("requires a disposable PostgreSQL history fixture")
	}
	f := newObservationFixture(t)
	f.exec(`INSERT INTO nodes(id,project_id,name,ip,status,management_mode)
 SELECT 'n'||i,'p','Machine '||i,'192.0.2.'||i,'active','axottle_managed' FROM generate_series(2,16)i;
 INSERT INTO agents(id,node_id,auth_token_hash,status,capabilities_json,last_heartbeat_at)
 SELECT 'a'||i,'n'||i,'hash'||i,'online','{}',now() FROM generate_series(2,16)i;
 UPDATE agents SET enrolled_at=now()-interval '14 days',last_metrics_at=now();
 INSERT INTO node_metrics(node_id,agent_id,cpu_percent,ts)
 SELECT node_id,id,CASE WHEN s=0 THEN 31 ELSE 14 END,now()-s*interval '30 seconds'
 FROM generate_series(0,17999)s CROSS JOIN agents;
 ANALYZE agents; ANALYZE nodes; ANALYZE node_metrics;`)
	const query = `SELECT n.id,m.cpu_percent FROM nodes n JOIN agents a ON a.node_id=n.id ` + nodeLatestMetric + ` WHERE n.project_id='p'`
	var count int
	if err := f.db.QueryRow("SELECT count(*) FROM (" + query + ") d WHERE cpu_percent=31").Scan(&count); err != nil || count != 16 {
		t.Fatal("wrong latest readings", count, err)
	}
	var plan []struct {
		Root struct {
			Hits  int `json:"Shared Hit Blocks"`
			Reads int `json:"Shared Read Blocks"`
		} `json:"Plan"`
		Millis float64 `json:"Execution Time"`
	}
	var raw []byte
	if err := f.db.QueryRow("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) " + query).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &plan); err != nil || len(plan) != 1 {
		t.Fatal("could not read plan", err)
	}
	blocks := plan[0].Root.Hits + plan[0].Root.Reads
	t.Logf("16 nodes, 288000 samples: %.3f ms, %d blocks", plan[0].Millis, blocks)
	// Allow for differences in PostgreSQL versions and page layout. Never
	// constrain wall-clock time in CI. A full history uses thousands of pages.
	if blocks == 0 || blocks > 16*64 {
		t.Errorf("latest metric lookup touched %d blocks", blocks)
	}
}

// Use the card lookup as a reference on identical data. Timings are
// diagnostic only: the regression is a full resource scan per relay.
func TestNodeDirectoryLoadPostgres(t *testing.T) {
	if os.Getenv("AXOTTLE_TEST_MIXED_LOAD") != "1" {
		t.Skip("requires the bounded load fixture")
	}
	f := newObservationFixture(t)
	f.exec(`INSERT INTO nodes(id,project_id,name,ip,node_type)
 SELECT 'm'||k,'p','Machine '||k,'192.0.2.'||k, CASE WHEN k<=30 THEN 'relay' ELSE 'node' END FROM generate_series(1,150) k;
 INSERT INTO connection_bundles(id,project_id,name,status,work_state,active_version_id)
 SELECT 'b'||k, 'p','Flow '||k,'applied','applied','v'||k FROM generate_series(1,200) k;
 INSERT INTO node_config_contributions(id,node_id,bundle_id,version_id,profile_role)
 SELECT 'id'||k,'m'||(k%120+31),'b'||k,'v'||k,'entry' FROM generate_series(1,200) k;
 INSERT INTO flow_generated_resources(id,bundle_id,version_id,resource_type,resource_id,metadata_json)
 SELECT 'r'||k,'b'||(k%200+1), CASE WHEN k>10000 THEN 'old' ELSE 'v' END||(k%200+1),'host','res'||k,
 CASE WHEN k % 20 < 2 THEN jsonb_build_object('tcp_relay_id','m'||(k/20%30+1)) ELSE '{}'::jsonb END
 FROM generate_series(1,30000) k;
 ANALYZE flow_generated_resources; ANALYZE nodes; ANALYZE node_config_contributions; ANALYZE connection_bundles;`)

	const projection = "SELECT id,active_flows_json FROM ("
	compare := "WITH list AS (" + projection + nodeDirectoryList + nodeListOrder + ") d), cards AS (" + projection + nodeDirectoryDetail + nodeListOrder + ") d) " +
		"SELECT count(*) FROM list FULL JOIN cards USING(id) WHERE list.active_flows_json IS DISTINCT FROM cards.active_flows_json"
	var different int
	if err := f.db.QueryRow(compare, "p").Scan(&different); err != nil {
		t.Fatal(err)
	}
	if different != 0 {
		t.Fatalf("list and detail differ on %d machines", different)
	}
	type plan struct {
		Kind     string `json:"Node Type"`
		Table    string `json:"Relation Name"`
		Parallel bool   `json:"Parallel Aware"`
		Loops    int    `json:"Actual Loops"`
		Rows     int    `json:"Actual Rows"`
		Hits     int    `json:"Shared Hit Blocks"`
		Reads    int    `json:"Shared Read Blocks"`
		Plans    []plan
	}
	for _, tc := range []struct{ name, query string }{{"per-node", nodeDirectoryDetail}, {"directory", nodeDirectoryList}} {
		var timings []float64
		for i := 0; i < 5; i++ {
			var raw []byte
			err := f.db.QueryRow("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON, TIMING OFF) "+tc.query+nodeListOrder, "p").Scan(&raw)
			if err != nil {
				t.Fatal(err)
			}
			var result []struct {
				Plan   plan
				Millis float64 `json:"Execution Time"`
			}
			if err = json.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}
			root := result[0].Plan
			if root.Rows != 151 {
				t.Fatalf("returned %d rows", root.Rows)
			}
			var scans int
			var walk func(plan)
			walk = func(p plan) {
				if p.Table == "flow_generated_resources" && p.Kind == "Seq Scan" && !p.Parallel {
					scans += p.Loops
				}
				for _, child := range p.Plans {
					walk(child)
				}
			}
			walk(root)
			if tc.query == nodeDirectoryList && scans > 1 {
				t.Errorf("%d repeated resource scans", scans)
			}
			if i == 4 {
				t.Logf("%s: resource scans=%d shared hits=%d reads=%d", tc.name, scans, root.Hits, root.Reads)
			}
			timings = append(timings, result[0].Millis)
		}
		slices.Sort(timings)
		t.Logf("%s: median execution %.3f ms", tc.name, timings[2])
	}
}
