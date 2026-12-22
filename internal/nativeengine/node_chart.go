package nativeengine

import (
	"encoding/json"
	"net/http"
)

// Enrolling a replacement updates the existing agent in place. Its id alone
// cannot distinguish readings from the previous installation.
const metricReceived = `coalesce((m.extra_json->>'received_at')::timestamptz,a.last_metrics_at)`

// Keep the index range on (node_id, ts) separate from the validity check.
// The agent and clock checks are correlated. Costing them as independent
// predicates can make PostgreSQL fetch and sort the whole history for LIMIT 1.
// Missing receipt or agent information cannot confirm a valid reading.
const currentMetric = `m.ts>=a.enrolled_at AND coalesce(m.agent_id=a.id
 AND ` + metricReceived + ` BETWEEN a.enrolled_at AND now()+interval '1 minute'
 AND m.ts<=least(now(),` + metricReceived + `)+interval '1 minute',false)`
const validCPU = `CASE WHEN m.cpu_percent BETWEEN 0 AND 100 AND m.extra_json->>'cpu_missing' IS DISTINCT FROM 'true'
 THEN m.cpu_percent END`
const validMemory = `CASE WHEN m.mem_total_bytes>0 AND m.mem_used_bytes BETWEEN 0 AND m.mem_total_bytes
 AND m.extra_json->>'mem_missing' IS DISTINCT FROM 'true' THEN 100.0*m.mem_used_bytes/m.mem_total_bytes END`
const validDisk = `CASE WHEN m.disk_total_bytes>0 AND m.disk_used_bytes BETWEEN 0 AND m.disk_total_bytes
 AND m.extra_json->>'disk_missing' IS DISTINCT FROM 'true' THEN 100.0*m.disk_used_bytes/m.disk_total_bytes END`

// Bound the response to one average per minute, without truncating the start
// of the requested period at high sample rates. Missing minutes remain gaps.
// The agent counts bytes per second. Convert to decimal Mbit/s only here.
// Disk growth compares actual first/last measurements, never rounded
// percentages. A resize within the interval makes the comparison ambiguous.
const chartSQL = `WITH readings AS (
 SELECT m.ts, m.disk_total_bytes, m.disk_used_bytes,
 ` + validCPU + ` AS cpu,` + validMemory + ` AS memory,` + validDisk + ` AS disk,
 CASE WHEN m.net_rx_bps BETWEEN 0 AND 1e13 AND m.extra_json->>'rx_missing' IS DISTINCT FROM 'true' THEN m.net_rx_bps END AS rx,
 CASE WHEN m.net_tx_bps BETWEEN 0 AND 1e13 AND m.extra_json->>'tx_missing' IS DISTINCT FROM 'true' THEN m.net_tx_bps END AS tx
 FROM node_metrics m JOIN agents a ON a.node_id=m.node_id AND a.role='node'
 JOIN nodes n ON n.id=a.node_id AND n.management_mode IS DISTINCT FROM 'agentless'
 WHERE m.node_id=$1 AND m.ts BETWEEN now()-$2::int*interval '1 hour' AND now() AND ` + currentMetric + `
 ), samples AS (
 SELECT date_trunc('minute',ts) AS at, avg(cpu) AS cpu, avg(memory) AS memory, avg(disk) AS disk,
 avg(rx)*8/1000000 AS rx, avg(tx)*8/1000000 AS tx FROM readings GROUP BY 1
 ), storage AS (
 SELECT min(ts) AS first_at, max(ts) AS at,
 (array_agg(disk_used_bytes ORDER BY ts))[1] AS first_used,
 (array_agg(disk_used_bytes ORDER BY ts DESC))[1] AS used,
 (array_agg(disk_total_bytes ORDER BY ts DESC))[1] AS total,
 min(disk_total_bytes)=max(disk_total_bytes) AS stable
 FROM readings WHERE disk IS NOT NULL
 )
 SELECT json_build_object('as_of',now(),'hours',$2::int,
 'storage',(SELECT row_to_json(storage) FROM storage WHERE at IS NOT NULL),
 'samples',coalesce(json_agg(samples ORDER BY at),'[]'::json)) FROM samples`

// Called after the normal metrics handler checks project and nodes.view.
func (a *APIPlane) nodeChart(w http.ResponseWriter, r *http.Request, nodeID string) {
	hours := 1
	switch r.URL.Query().Get("range") {
	case "", "1h":
	case "6h":
		hours = 6
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "expected range=1h or 6h"})
		return
	}
	var series json.RawMessage
	if err := a.db.QueryRowContext(r.Context(), chartSQL, nodeID, hours).Scan(&series); err != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, series)
}
