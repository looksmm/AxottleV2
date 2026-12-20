package flowtools

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func TestNodeChart(t *testing.T) {
	db := engineFixture(t, "nodes agents node_services node_metrics")
	fixtureSQL(t, db, `INSERT INTO nodes(id,project_id,name,ip) VALUES('n','project','Entry','192.0.2.1');
 INSERT INTO agents(id,node_id,auth_token_hash,enrolled_at,last_metrics_at)
 VALUES('a','n','dummy',now()-interval '5 hours', now());
 INSERT INTO node_services(node_id,agent_id,name,state,ts) VALUES
 ('n','a','active.service','active',now()),('n','old','previous.service','failed',now()),('n','a','old.service','failed',now()-interval '6 hours');
 INSERT INTO node_metrics(node_id,agent_id,ts,cpu_percent,mem_used_bytes,mem_total_bytes,net_rx_bps,net_tx_bps,extra_json) VALUES
 ('n','old',now(),72,77,100,100,100,'{}'),
 ('n','a',now()-interval '330 minutes',75,77,100,100,100,'{}'),
 ('n','a',now()-interval '4 hours',0,0,100,0,125000,'{}'),
 ('n','a',now()-interval '3 minutes',0,0,100,0,0,'{"cpu_missing":true,"mem_missing":true,"rx_missing":true}'),
 ('n','a',now()+interval '10 minutes',84,55,100,0,0,'{}');
 INSERT INTO node_metrics(node_id,agent_id,ts,cpu_percent,net_rx_bps)
 SELECT 'n','a',date_trunc('minute',now())-interval '2 minutes',i%2*20,250000 FROM generate_series(1,1100) i;`)
	api := nativeengine.NewAPIPlane(db, nil)
	read := func(path string, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		if !api.Handle(w, fixtureRequest("GET", "nodes/n/agent/"+path, "")) || w.Code != code {
			t.Fatalf("%s HTTP %d: %.125s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	chart := func(period string) []map[string]any {
		t.Helper()
		var data struct{ Samples []map[string]any }
		if err := json.Unmarshal([]byte(read("metrics?view=chart&range="+period, 200)), &data); err != nil {
			t.Fatal(err)
		}
		return data.Samples
	}
	series := chart("6h")
	if len(series) != 3 || series[0]["rx"] != float64(0) || series[0]["tx"] != float64(1) || series[0]["memory"] != float64(0) ||
		series[1]["cpu"] != nil || series[1]["rx"] != nil || series[1]["memory"] != nil ||
		series[2]["cpu"] != float64(10) || series[2]["rx"] != float64(2) || series[2]["disk"] != nil {
		t.Fatalf("bad series %#v", series)
	}
	if len(chart("1h")) != 2 {
		t.Fatal("range")
	}
	read("metrics?view=chart&range=24h", 400)
	services := read("services?view=current", 200)
	if !strings.Contains(services, "active.service") || strings.Contains(services, "old.service") || strings.Contains(services, "previous.service") {
		t.Fatal(services)
	}
	fixtureSQL(t, db, "UPDATE agents SET enrolled_at=now()")
	if len(chart("6h")) > 0 || strings.Contains(read("services?view=current", 200), "active.service") {
		t.Fatal("stale data after re-enrolment")
	}
	fixtureSQL(t, db, `UPDATE admins SET permissions='[]'`)
	read("metrics?view=chart", 403)
}
