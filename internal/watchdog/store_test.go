package watchdog

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2/internal/sitehealth"
)

func TestInspectLatestWatchJobPostgres(t *testing.T) {
	ctx := t.Context()
	db := openWatchFixture(t)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(watchFixtureSQL(t, "install", "rollout"))
	exec(`INSERT INTO projects(id,name) VALUES ('rollout','Rollout');
 INSERT INTO nodes(id,project_id,name,ip,management_mode,status) VALUES
 ('edge','rollout','Edge','192.0.2.11','axottle_managed','active');
 INSERT INTO agents(id,node_id,auth_token_hash,status,last_heartbeat_at) VALUES
 ('current','edge','test-current','online',now())`)
	var now time.Time
	if err := tx.QueryRowContext(ctx, "SELECT now()").Scan(&now); err != nil {
		t.Fatal(err)
	}
	n := online(now)
	n.ID, n.AgentID = "edge", "current"
	n.Inbounds = []inbound{{Port: "443", Listen: "0.0.0.0", Network: "raw"}}
	_, legacy := n.plan(now)
	n.Origin = &originCheck{Deployment: "page", Domain: "edge.example.org", Version: "v2", SHA: "digest"}
	_, upgraded := n.plan(now)
	old, current := legacy[0], upgraded[0]
	complete := func(id string, p probe, age time.Duration) {
		t.Helper()
		payload, err := json.Marshal(p.Payload)
		if err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO agent_tasks(id,node_id,agent_id,kind,payload_json,status,created_by,created_at,finished_at,result_json)
 VALUES ($1,'edge',$2,'listener.inspect',$3::jsonb,'succeeded','axottle-watch',$4,now(),
 '{"selfsteal":"ok","targets":[{"port":443,"protocol":"tcp","supported":true,
 "sockets":[{"local_addr":"0.0.0.0:443","owners":[{"process":"xray","exe":"/xray"}]}]}]}')`,
			id, n.AgentID, payload, now.Add(-age))
	}
	run := func(p probe, write, wantQueued bool, wantListener, wantOrigin string) []check {
		t.Helper()
		var signals sitehealth.Signals
		checks, queued, err := inspect(ctx, tx, now, n, p, write, 5*time.Minute, &signals)
		if err != nil || queued != wantQueued || signals.Listeners.Status != wantListener || signals.Local.Status != wantOrigin {
			t.Fatalf("inspect: queued=%v listeners=%q origin=%q checks=%+v err=%v",
				queued, signals.Listeners.Status, signals.Local.Status, checks, err)
		}
		return checks
	}

	complete("first", old, 3*time.Minute)
	run(old, false, false, "ok", "")
	if checks := run(current, false, false, "", ""); len(checks) != 0 {
		t.Fatal("first SelfSteal sample must wait for a matching result", checks)
	}
	n.Busy = true
	run(current, true, false, "", "")
	n.Busy = false
	run(current, true, true, "", "")
	run(current, true, false, "", "") // already pending
	run(old, false, false, "ok", "")  // a pending task cannot hide a result
	exec(`UPDATE agent_tasks SET agent_id='current',status='succeeded',created_at=now()-interval '2 minutes',
 finished_at=now()-interval '1 minute',result_json=(SELECT result_json FROM agent_tasks WHERE id='first')
 WHERE node_id='edge' AND status='pending'`)
	run(current, true, false, "ok", "ok")
	// Reverting to the old request must not revive "first", even when it
	// finished later than the new job and is still within the interval.
	run(old, false, false, "", "")
	complete("other-agent", current, time.Minute)
	// Replacing an agent leaves its old tasks with a NULL agent_id.
	exec(`UPDATE agent_tasks SET agent_id=NULL WHERE id='other-agent'`)
	run(current, true, true, "", "")
	exec(`UPDATE agent_tasks SET status='running',created_at=now()-interval '16 minutes' WHERE node_id='edge' AND status='pending'`)
	run(current, true, true, "", "")
	exec(`UPDATE agent_tasks SET status='leased' WHERE node_id='edge' AND status='pending'`)
	run(current, true, false, "", "")
}
