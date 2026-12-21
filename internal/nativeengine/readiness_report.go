package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"time"
)

// Group equal counter pairs before transfer. Casting the JSON scalars to
// text preserves the distinction between an integer and a quoted string.
// This is a rolling 24-hour total of checks from other managed nodes.
// The detail endpoint's 400 most recent events can cover much less than
// a day. Exclude old website probes of relays just as availability.History does.
const readinessHistorySQL = `WITH eligible AS (
 SELECT id,node_type FROM nodes
 WHERE project_id=$1 AND node_type<>'bot_runner' AND status='active' AND management_mode='axottle_managed'
)
SELECT h.node_id,(h.reading->'ok')::text,(h.reading->'total')::text,count(*),
 bool_and((h.reading->'at')::text IS NOT DISTINCT FROM h.ts::text)
 FROM axottle_path_history h
 JOIN eligible n ON n.id=h.node_id
 JOIN eligible s ON s.id=h.source AND s.id<>n.id
 WHERE h.project_id=$1 AND h.ts BETWEEN $2 AND $3
 AND (n.node_type<>'relay' OR h.reading->>'revision' LIKE 'relay:%')
 GROUP BY 1,2,3`

type readinessCounts struct {
	total, bad int64
	invalid    bool
}

func readinessHistory(ctx context.Context, db *sql.DB, pid string, ids []string, now time.Time) (map[string]readinessCounts, error) {
	out := make(map[string]readinessCounts)
	if len(ids) < 2 {
		return out, nil
	}
	rows, err := db.QueryContext(ctx, readinessHistorySQL, pid, now.Add(-24*time.Hour).Unix(), now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var passed, attempts []byte
		var valid bool
		var samples int64
		if err := rows.Scan(&id, &passed, &attempts, &samples, &valid); err != nil {
			return nil, err
		}
		c := out[id]
		ok, e1 := strconv.ParseInt(string(passed), 10, 32)
		total, e2 := strconv.ParseInt(string(attempts), 10, 32)
		if !valid || e1 != nil || e2 != nil || ok < 0 || total < ok {
			c = readinessCounts{invalid: true}
		} else if !c.invalid {
			c.total += samples * total
			c.bad += samples * (total - ok)
		}
		out[id] = c
	}
	return out, rows.Err()
}

// Select the current project in one round trip. The caller also checks
// the agent against the inventory snapshot before exposing a result.
func (a *APIPlane) readinessRegions(ctx context.Context, pid string, ids []string, now time.Time) (map[string]RegionCheckJob, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if err := a.ensureRegionTable(ctx); err != nil {
		return nil, err
	}
	rows, err := a.db.QueryContext(ctx, `SELECT node_id,agent_id,state,started_at,finished_at,rows_json
 FROM node_egress_region_checks WHERE project_id=$1 AND node_id=ANY($2::text[])`, pid, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]RegionCheckJob)
	for rows.Next() {
		var j RegionCheckJob
		var raw []byte
		if err := rows.Scan(&j.NodeID, &j.AgentID, &j.State, &j.StartedAt, &j.FinishedAt, &raw); err != nil {
			return nil, err
		}
		if j.State == "pending" && (j.StartedAt == nil || now.Sub(*j.StartedAt) > 95*time.Second) {
			j.State = "timeout"
		}
		if j.State == "done" && (j.FinishedAt == nil || json.Unmarshal(raw, &j.Rows) != nil) {
			j.State = "unavailable"
		}
		out[j.NodeID] = j
	}
	return out, rows.Err()
}
