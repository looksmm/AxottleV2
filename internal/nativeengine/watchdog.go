package nativeengine

import "context"

// Watch is optional. Only join current observations in the installation's
// original project. An expired sample is never evidence of service health.
func (a *APIPlane) workloadJoin(ctx context.Context) string {
	var installed bool
	if err := a.db.QueryRowContext(ctx, `SELECT to_regclass('axottle_watch.runtime') IS NOT NULL`).Scan(&installed); err != nil || !installed {
		return ` LEFT JOIN (SELECT NULL::text health,NULL::text services,NULL::text warp,NULL::jsonb incidents) w ON false `
	}
	return ` LEFT JOIN (
 SELECT s.node_id,sc.project_id,
 CASE WHEN s.checked_at>=now()-interval '2 minutes' THEN s.health ELSE 'unknown' END health,
 CASE WHEN s.checked_at>=now()-interval '2 minutes' THEN s.services ELSE 'unknown' END services,
 CASE WHEN s.checked_at>=now()-interval '2 minutes' THEN s.warp ELSE 'unknown' END warp,
 CASE WHEN s.checked_at>=now()-interval '2 minutes' AND coalesce((SELECT (value_json->'notification_channels') ? 'panel'
 FROM system_settings WHERE key='health.settings'),true) THEN s.incidents ELSE '[]'::jsonb END incidents
 FROM axottle_watch.snapshot s CROSS JOIN axottle_watch.scope sc
 ) w ON w.node_id=n.id AND w.project_id=n.project_id AND n.status='active' AND n.management_mode='axottle_managed' `
}

const agentStatusSQL = `CASE WHEN n.management_mode='agentless' THEN 'agentless'
 WHEN a.last_heartbeat_at < now()-interval '2 minutes' THEN 'offline'
 ELSE coalesce(a.status,ncs.agent_status,'offline') END`

// Core already computes live connectivity. Do not duplicate that incident
// when Watch also confirms it. Mutes and project/Flow filters apply to both.
func (a *APIPlane) incidentScope(ctx context.Context) string {
	return ` FROM nodes n
 LEFT JOIN agents a ON a.node_id=n.id ` + a.workloadJoin(ctx) + `
 CROSS JOIN LATERAL (
    SELECT 'agent_offline' AS key,'Агент не на связи' AS title,a.last_heartbeat_at AS since
    WHERE a.status IS DISTINCT FROM 'online' OR a.last_heartbeat_at<now()-interval '2 minutes'
    UNION ALL
    SELECT i.key,i.title,i.since FROM jsonb_to_recordset(w.incidents) AS i(key text,title text,since timestamptz)
    WHERE i.key<>'agent_offline'
 ) issue
 WHERE n.status <> 'removed' AND n.management_mode IS DISTINCT FROM 'agentless'
 AND (n.status<>'imported' OR a.id IS NOT NULL) AND ($1 = '' OR n.project_id = $1)
 AND NOT EXISTS(SELECT 1 FROM node_suppressions ns WHERE ns.node_id = n.id AND ns.state = 'active' AND ns.suppress_health AND (ns.expires_at IS NULL OR ns.expires_at > now()))
 AND NOT EXISTS(SELECT 1 FROM health_incident_mutes m WHERE m.node_id=n.id AND m.problem_key=issue.key)` + healthNodeFilter
}
