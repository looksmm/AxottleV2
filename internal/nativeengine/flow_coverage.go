package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// Pool membership in the catalog is not sufficient. Count the intersection
// with actual active contributions of the version being displayed.
func (a *APIPlane) poolCoverage(ctx context.Context, pid, filter string) (map[string]flowCell, error) {
	rows, err := a.db.QueryContext(ctx, `
 WITH refs AS (
 SELECT b.id AS flow,b.active_version_id AS version,x->>'id' AS block,
 x#>>'{data,node_group_id}' AS gid
 FROM connection_bundles b JOIN connection_bundle_versions v ON v.id=b.active_version_id AND v.bundle_id=b.id
 CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(v.graph_snapshot_json->'blocks')='array'
 THEN v.graph_snapshot_json->'blocks' ELSE '[]' END) x
 WHERE b.project_id=$1 AND b.status<>'archived' AND b.work_state<>'archived'
 AND x->>'type'='transit_node' AND coalesce(x#>>'{data,node_group_id}','')<>''
 ), usage AS (
 SELECT gid,count(distinct flow) AS blast FROM refs GROUP BY gid
 ), inventory AS (
 SELECT r.*,g.name,CASE WHEN g.policy_json->>'minimum_healthy' ~ '^[1-9][0-9]{0,5}$'
 THEN (g.policy_json->>'minimum_healthy')::int ELSE 1 END AS minimum,
 m.enabled,m.drained,n.status='removed' AS removed,
 n.id IS NOT NULL AND m.enabled AND NOT m.drained AND n.status<>'removed' AS eligible,
 c.id IS NOT NULL AS applied,n.id AS node_id, n.management_mode='agentless' AS agentless,
 usage.blast, `+nodeHeartbeat+` AS last_heartbeat_at,
 CASE WHEN a.id IS NULL OR a.last_heartbeat_at IS NULL THEN 'unknown'
 WHEN a.status='offline' THEN 'offline'
 WHEN (`+nodeHeartbeat+`) IS NULL THEN 'unknown'
 WHEN NOT (`+nodeOnline+`) THEN 'offline'
 WHEN svc.state='active' THEN 'ok'
 WHEN svc.state IN ('inactive','failed') THEN 'offline' ELSE 'unknown' END AS state
 FROM refs r JOIN usage ON usage.gid=r.gid LEFT JOIN node_groups g ON g.id=r.gid AND g.project_id=$1
 LEFT JOIN node_group_members m ON m.group_id=g.id
 LEFT JOIN nodes n ON n.id=m.node_id AND n.project_id=$1
 LEFT JOIN node_config_contributions c ON c.node_id=n.id AND c.bundle_id=r.flow AND c.version_id=r.version AND c.status='active' AND c.profile_role='transit'
 LEFT JOIN agents a ON a.node_id=n.id AND n.management_mode<>'agentless'
 LEFT JOIN LATERAL (
   SELECT state FROM node_services
   WHERE node_id=a.node_id AND agent_id=a.id AND ts>=a.enrolled_at
    AND ts BETWEEN now()-interval '3 minutes' AND now()+interval '1 minute'
    AND name IN ('docker:remnanode','remnanode.service')
   ORDER BY ts DESC,(state='active') DESC,(name='docker:remnanode') DESC LIMIT 1
 ) svc ON true
 WHERE ($2='' OR r.flow=$2)
 )
 SELECT flow,block,gid,coalesce(name,''),minimum,
 count(*) FILTER(WHERE eligible),count(*) FILTER(WHERE applied),
 count(*) FILTER(WHERE applied AND state='ok'),count(*) FILTER(WHERE applied AND state='offline'),
 count(*) FILTER(WHERE NOT enabled),count(*) FILTER(WHERE drained),count(*) FILTER(WHERE removed),
 max(last_heartbeat_at) FILTER(WHERE applied),
 max(blast),count(*) FILTER(WHERE applied AND agentless),
 coalesce(json_agg(node_id ORDER BY node_id) FILTER(WHERE applied AND state='offline'),'[]'),
 count(*) FILTER(WHERE applied IS DISTINCT FROM eligible)
 FROM inventory i GROUP BY flow,block,gid,name,minimum ORDER BY flow,block`, pid, filter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cells := map[string]flowCell{}
	for rows.Next() {
		var id, block, gid, name string
		var minCount, eligible, applied, online, failed, disabled, drained, removed, blast, agentless, changed int
		var failedJSON []byte
		var at sql.NullTime
		if err := rows.Scan(&id, &block, &gid, &name, &minCount, &eligible, &applied, &online, &failed, &disabled, &drained, &removed, &at, &blast, &agentless, &failedJSON, &changed); err != nil {
			return nil, err
		}
		status, code := "ok", "pool_ok"
		var failedIDs []string
		if err := json.Unmarshal(failedJSON, &failedIDs); err != nil {
			return nil, err
		}
		expected := applied - agentless
		unknown := expected - online - failed
		switch {
		case name == "":
			status, code = "warning", "pool_catalog_missing"
		case eligible < minCount:
			status, code = "warning", "pool_catalog_below_minimum"
		case expected == 0:
			status, code = "unknown", "pool_runtime_unavailable"
		case online+unknown+agentless < minCount:
			status, code = "critical", "pool_runtime_below_minimum"
		case failed > 0:
			status, code = "warning", "pool_member_degraded"
		case changed > 0:
			status, code = "warning", "pool_changes_waiting"
		case unknown > 0 || online < minCount:
			status, code = "unknown", "pool_runtime_partial"
		}
		detail := cell(status, code, at, online+failed, expected)
		detail["agentless_members"], detail["failed_node_ids"] = agentless, failedIDs
		detail["block_id"], detail["group_id"], detail["group_name"] = block, gid, name
		detail["minimum_healthy"], detail["eligible_members"], detail["applied_members"] = minCount, eligible, applied
		detail["healthy_runtime_members"], detail["failed_runtime_members"] = online, failed
		detail["stale_runtime_members"], detail["unknown_runtime_members"], detail["blast_radius_flows"] = 0, unknown, blast
		detail["excluded"] = map[string]int{"disabled": disabled, "drained": drained, "removed": removed}
		agg := cells[id]
		if agg == nil {
			agg = cell(status, code, at, 0, 0)
			agg["pools"] = []flowCell{}
			cells[id] = agg
		}
		rank := map[string]int{"critical": 3, "warning": 2, "unknown": 1, "ok": 0}
		if rank[status] > rank[agg["status"].(string)] || (code == "pool_member_degraded" && agg["status"] == "warning") {
			agg["status"], agg["code"] = status, code
		}
		agg["pools"] = append(agg["pools"].([]flowCell), detail)
		agg["expected_evidence"] = agg["expected_evidence"].(int) + expected
		agg["available_evidence"] = agg["available_evidence"].(int) + online + failed
		if prev, _ := agg["observed_at"].(time.Time); at.Valid && at.Time.After(prev) {
			agg["observed_at"] = at.Time
		}
		agg["freshness"] = "fresh"
		if agg["available_evidence"] == 0 {
			agg["freshness"] = "unknown"
		} else if agg["available_evidence"] != agg["expected_evidence"] {
			agg["freshness"] = "partial"
		}
	}
	return cells, rows.Err()
}

func (a *APIPlane) regionalCoverage(ctx context.Context, pid, filter string) (map[string]flowCell, error) {
	rows, err := a.db.QueryContext(ctx, `
 (SELECT DISTINCT ON (b.id,p.id,e.entry_block_id) b.id,p.id,p.name,p.region,coalesce(e.entry_block_id,''),e.status,e.checked_at,900 AS ttl
 FROM external_probe_results e JOIN external_probe_providers p ON p.id=e.provider_id
 JOIN connection_bundles b ON b.id=e.connection_unit_id
 JOIN connection_bundle_versions v ON v.bundle_id=b.id AND v.id=b.active_version_id
 WHERE b.project_id=$1 AND ($2='' OR b.id=$2) AND p.status='enabled' AND p.id NOT LIKE 'probe-v1-%'
 AND e.checked_at>=greatest(v.applied_at,now()-interval '24 hours') AND e.checked_at<=now()
 ORDER BY b.id,p.id,e.entry_block_id,e.checked_at DESC,e.id DESC)
 UNION ALL
 SELECT DISTINCT b.id,p.id,p.name,p.name||' · TCP '||(t->>'port'),c.id,
 CASE WHEN to_timestamp((r->>'at')::bigint)>=greatest(v.applied_at,c.applied_at) THEN r->>'status' ELSE '' END,
 to_timestamp(coalesce((r->>'at')::bigint,0)),(p.metadata_json->'policy'->>'interval')::int*60+120
 FROM external_probe_providers p
 CROSS JOIN LATERAL jsonb_array_elements(p.metadata_json->'policy'->'targets') t
 JOIN nodes n ON n.id=t->>'node_id' AND n.ip=t->>'address' AND n.project_id=$1 AND n.status='active'
 JOIN node_config_contributions c ON c.node_id=n.id AND c.status='active' AND c.profile_role='entry'
 JOIN connection_bundles b ON b.id=c.bundle_id AND b.active_version_id=c.version_id AND b.project_id=n.project_id
 JOIN connection_bundle_versions v ON v.bundle_id=b.id AND v.id=b.active_version_id
 CROSS JOIN LATERAL (SELECT p.metadata_json->'readings'->(n.id||':'||(t->>'port'))) s(r)
 WHERE p.status='enabled' AND p.id LIKE 'probe-v1-%' AND p.metadata_json->>'project'=$1
 AND ($2='' OR b.id=$2) AND EXISTS (
 SELECT FROM jsonb_array_elements(CASE WHEN jsonb_typeof(c.body_fragment_json->'inbounds')='array'
 THEN c.body_fragment_json->'inbounds' END) i WHERE i->>'port'=t->>'port'
 AND coalesce(i->>'listen','') IN ('','*','::','0.0.0.0',n.ip))`, pid, filter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cells := map[string]flowCell{}
	for rows.Next() {
		var id, provider, name, region, block, status string
		var at time.Time
		var ttl int
		if err := rows.Scan(&id, &provider, &name, &region, &block, &status, &at, &ttl); err != nil {
			return nil, err
		}
		agg := cells[id]
		if agg == nil {
			agg = cell("ok", "regional_ok", sql.NullTime{Time: at, Valid: true}, 0, 0)
			agg["regions"] = []flowCell{}
			agg["freshness"] = "fresh"
			cells[id] = agg
		}
		state, code, freshness := "ok", "regional_ok", "fresh"
		switch {
		case status == "" || at.Unix() == 0:
			state, code, freshness = "unknown", "regional_unchecked", "unknown"
		case time.Since(at) > time.Duration(ttl)*time.Second:
			state, code, freshness = "unknown", "regional_stale", "stale"
		case status == "blocked" || status == "unreachable" || status == "closed":
			state, code = "critical", "regional_blocked"
		case status == "partial":
			state, code = "warning", "regional_partial"
		case status != "ok" && status != "reachable" && status != "healthy":
			state, code, freshness = "unknown", "regional_provider_unavailable", "unknown"
		}
		agg["expected_evidence"] = agg["expected_evidence"].(int) + 1
		if state != "unknown" {
			agg["available_evidence"] = agg["available_evidence"].(int) + 1
		}
		if state == "critical" || state == "warning" && agg["status"] != "critical" || state == "unknown" && agg["status"] == "ok" {
			agg["status"], agg["code"], agg["freshness"] = state, code, freshness
		}
		agg["regions"] = append(agg["regions"].([]flowCell), flowCell{"provider_id": provider, "provider_name": name, "region": region, "block_id": block, "checked_at": at, "status": state, "code": code, "freshness": freshness})
	}
	return cells, rows.Err()
}
