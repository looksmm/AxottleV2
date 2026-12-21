package nativeengine

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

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
