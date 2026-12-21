package nativeengine

// A node reader can see the machine's traffic status, but route names
// and identifiers are scoped to readers of the project's Flow directory.
func redactNodeSummary(op *Operator, item map[string]any) {
	redactSecurity(op, item)
	if item["management_mode"] == "agentless" {
		item["health_status"] = "unknown"
		for _, k := range []string{"agent_version", "capabilities", "services", "last_heartbeat_at", "last_seen_at",
			"cpu_percent", "mem_percent", "disk_percent", "load_avg_1", "uptime_seconds"} {
			delete(item, k)
		}
	}
	if !op.Can("connection_units.view") {
		delete(item, "flows")
		delete(item, "connection_units")
		delete(item, "memberships")
		delete(item, "pools")
	}
}

// Read the sample, its validity and its time from the same observation.
// Heartbeats and services also write node_current_status.updated_at, so
// that column cannot establish the age of either observation.
const nodeDirectoryBase = nodeColumns + `
 jsonb_build_object(
   'as_of',now(),'has_agent',a.id IS NOT NULL AND n.management_mode IS DISTINCT FROM 'agentless',
   'heartbeat_at',` + nodeHeartbeat + `,
   'metrics',CASE WHEN n.management_mode IS DISTINCT FROM 'agentless' AND m.ts IS NOT NULL THEN
     jsonb_build_object(
       'measured_at',m.ts, 'received_at',m.received_at,
       'cpu',` + validCPU + `, 'memory',` + validMemory + `, 'disk',` + validDisk + `,
       'memory_bytes',m.mem_total_bytes,'disk_bytes',m.disk_total_bytes,
       'uptime',nullif(m.uptime_seconds,0),'load',m.load_avg_1)
   END,
   'remnanode',CASE WHEN n.management_mode IS DISTINCT FROM 'agentless' THEN (
     SELECT jsonb_build_object('state',s.state,'at',s.ts)
     FROM node_services s WHERE s.node_id=n.id AND s.agent_id=a.id AND s.ts>=a.enrolled_at
       AND s.name IN ('docker:remnanode','remnanode.service') AND s.ts<=now()+interval '1 minute'
     ORDER BY s.ts DESC,(s.state='active') DESC,(s.name='docker:remnanode') DESC LIMIT 1
   ) END,
   'relay',(
     SELECT jsonb_build_object('backend',r.backend,'state',r.state,'port',r.port,'target',target.name,
       'checked_at',w.finished_at,'observation',obs.state,'verified',
       CASE WHEN obs.state='fresh' THEN w.status='succeeded' AND coalesce(w.result_json->>'verified','false')='true' END)
     FROM core_tcp_relays r
     LEFT JOIN nodes target ON target.id=r.target_id AND target.project_id=n.project_id AND target.status<>'removed'
     ` + relayObservation + `
     WHERE r.node_id=n.id AND n.node_type='relay'
   )
 )
` + nodeFrom

const publishedFlow = `coalesce(b.active_version_id,'')<>'' AND b.status<>'archived' AND b.work_state<>'archived'`

// A single card can use the node index and skip the resource lookup entirely
// for non-relays. Keep the same version and role rules as the directory.
const nodeDirectoryDetail = nodeDirectoryBase + `
 LEFT JOIN LATERAL (
   SELECT json_agg(json_build_object('id',b.id,'name',b.name,'role',refs.role) ORDER BY b.name,b.id,refs.role) AS flows
   FROM (
     SELECT c.bundle_id,c.version_id,c.profile_role AS role
     FROM node_config_contributions c WHERE c.node_id=n.id AND c.status='active'
     UNION
     SELECT f.bundle_id,f.version_id,'relay'
     FROM flow_generated_resources f WHERE n.node_type='relay' AND f.metadata_json->>'tcp_relay_id'=n.id
   ) refs
   JOIN connection_bundles b ON b.id=refs.bundle_id AND b.project_id=n.project_id AND b.active_version_id=refs.version_id
   WHERE ` + publishedFlow + `
 ) links ON true`

// tcp_relay_id lives in JSON. Joining all visible relays in one pass avoids
// scanning every generated resource again for each relay in the list.
// UNION deduplicates multiple resources contributing the same Flow role.
const nodeDirectoryList = `WITH published AS (
 SELECT b.id,b.project_id,b.active_version_id,b.name FROM connection_bundles b
 WHERE ($1='' OR b.project_id=$1) AND ` + publishedFlow + `
)` + nodeDirectoryBase + `
 LEFT JOIN (
   SELECT node_id,project_id,
     json_agg(json_build_object('id',id,'name',name,'role',role) ORDER BY name,id,role) AS flows
   FROM (
     SELECT c.node_id,b.project_id,b.id,b.name,c.profile_role AS role
     FROM published b JOIN node_config_contributions c ON c.bundle_id=b.id AND c.version_id=b.active_version_id
     WHERE c.status='active'
     UNION
     SELECT r.id,b.project_id,b.id,b.name,'relay'
     FROM nodes r JOIN flow_generated_resources f ON f.metadata_json->>'tcp_relay_id'=r.id
     JOIN published b ON b.id=f.bundle_id AND b.active_version_id=f.version_id AND b.project_id=r.project_id
     WHERE r.node_type='relay' AND r.status<>'removed' AND ($1='' OR r.project_id=$1)
   ) refs
   GROUP BY node_id,project_id
 ) links ON links.node_id=n.id AND links.project_id=n.project_id`
