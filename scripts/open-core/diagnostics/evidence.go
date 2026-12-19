package main

// No raw payloads, response bodies, endpoint addresses or subscription IDs.
// Keep control paths and fallback node associations in separate series. The
// collector stores one checked_at per cycle, including incomplete cycles.
const routesSQL = `WITH samples AS (
 SELECT p.id,p.checked_at,p.connection_unit_id AS flow_id,
  CASE WHEN p.checked_at>now()-interval '24 hours' THEN 'last_24h' ELSE 'previous_24h' END AS period,
  p.details_json->>'active_revision' AS revision,p.details_json->>'path' AS path,
  p.details_json->>'check_kind' AS kind,p.node_id,p.details_json->>'node_source' AS association,
  p.details_json#>>'{timing,entry_family}' AS entry_family,p.details_json#>>'{timing,phase}' AS phase,
  p.details_json->>'site_http' AS root_http,p.error_code,p.status,
  p.details_json#>>'{timing,connect_ms}' AS connection,p.details_json#>>'{timing,tls_ms}' AS tls,
  p.details_json#>>'{timing,response_ms}' AS response
 FROM synthetic_probes p JOIN connection_bundles b ON b.id=p.connection_unit_id
 WHERE b.project_id=$1 AND p.probe_type='connection_path' AND p.details_json->>'source'='axottle_xray'
 AND p.checked_at>now()-interval '48 hours' AND p.checked_at<=now()
), ranked AS (
 SELECT *,dense_rank() OVER (PARTITION BY period,flow_id,revision,path,kind,node_id,association,entry_family
   ORDER BY checked_at DESC) AS cycle FROM samples
), grouped AS (
 SELECT period,flow_id,revision,path,kind,node_id,association,entry_family,
  count(*) FILTER(WHERE status='ok') AS passed,count(*) FILTER(WHERE status='failed') AS failed,
  count(*) FILTER(WHERE status IS DISTINCT FROM 'ok' AND status IS DISTINCT FROM 'failed') AS unmeasured,
  max(checked_at) FILTER(WHERE status='ok') AS last_ok,
  max(checked_at) FILTER(WHERE status='failed') AS last_failure,
  count(DISTINCT checked_at) FILTER(WHERE cycle<=3) AS recent_cycles,
  jsonb_agg(jsonb_strip_nulls(jsonb_build_object('at',checked_at,'status',status,'error',nullif(error_code,''),
   'phase',phase,'root_http',root_http,'connect_ms',connection,'tls_ms',tls,'response_ms',response))
   ORDER BY checked_at DESC,id DESC) FILTER(WHERE cycle<=3) AS recent,
  jsonb_agg(jsonb_strip_nulls(jsonb_build_object('at',checked_at,'error',error_code,'phase',phase,
   'root_http',root_http,'connect_ms',connection,'tls_ms',tls,'response_ms',response))
   ORDER BY checked_at,id) FILTER(WHERE status='failed') AS failures
 FROM ranked GROUP BY period,flow_id,revision,path,kind,node_id,association,entry_family
)
SELECT to_jsonb(g) FROM grouped g ORDER BY flow_id,path,node_id,entry_family,period`

// This inventory is not proof that a node or a resource is safe to remove.
// Literal references include both old snapshots and editable block data.
const bindingSQL = `WITH n AS (
 SELECT id,status,management_mode,domain,ip FROM nodes WHERE project_id=$1 AND id=$2
), groups AS (
 SELECT g.id FROM node_groups g,n WHERE g.project_id=$1 AND (
  EXISTS(SELECT FROM node_group_members m WHERE m.group_id=g.id AND m.node_id=n.id)
  OR position(to_json(n.id)::text IN g.graph_json::text)>0)
), needles AS (
 SELECT 'node' AS via,id AS value FROM n
 UNION SELECT 'pool',id FROM groups
 UNION SELECT 'address',ip FROM n
 UNION SELECT 'domain',domain FROM n
 UNION SELECT 'domain',d.domain FROM node_domains d,n WHERE d.node_id=n.id
), versions AS (
 SELECT b.id AS flow_id,v.id AS version_id,s.slot,b.status,b.work_state,v.graph_snapshot_json
 FROM connection_bundles b CROSS JOIN LATERAL
 (VALUES ('active',b.active_version_id),('draft',b.draft_version_id)) s(slot,vid)
 JOIN connection_bundle_versions v ON v.bundle_id=b.id AND v.id=s.vid WHERE b.project_id=$1
), refs AS (
 SELECT v.flow_id,v.slot,v.status,v.work_state,'graph' AS source,q.via
 FROM versions v,needles q WHERE nullif(q.value,'') IS NOT NULL AND
 (position(to_json(q.value)::text IN v.graph_snapshot_json::text)>0 OR
  EXISTS(SELECT FROM flow_graphs g JOIN flow_blocks f ON g.id=f.graph_id
   WHERE g.bundle_id=v.flow_id AND g.version_id=v.version_id
   AND position(to_json(q.value)::text IN f.data_json::text)>0))
 UNION
 SELECT v.flow_id,v.slot,v.status,v.work_state,r.resource_type,q.via
 FROM versions v JOIN flow_generated_resources r ON r.bundle_id=v.flow_id AND r.version_id=v.version_id
 CROSS JOIN needles q WHERE nullif(q.value,'') IS NOT NULL AND
 (r.resource_id=q.value OR position(to_json(q.value)::text IN r.metadata_json::text)>0)
 UNION
 SELECT v.flow_id,v.slot,v.status,v.work_state,'contribution','node'
 FROM versions v JOIN node_config_contributions c ON c.bundle_id=v.flow_id AND c.version_id=v.version_id
 JOIN n ON c.node_id=n.id WHERE c.status='active'
 UNION
 SELECT b.id,'bundle',b.status,b.work_state,'membership','node'
 FROM connection_bundle_nodes m JOIN n ON m.node_id=n.id JOIN connection_bundles b ON b.id=m.bundle_id
 WHERE b.project_id=$1
)
SELECT jsonb_build_object('node_id',n.id,'status',n.status,'mode',n.management_mode,
 'managed_watch_scope',n.status='active' AND n.management_mode='axottle_managed',
 'agents',coalesce((SELECT jsonb_agg(jsonb_build_object('status',a.status,'last_seen',a.last_heartbeat_at))
  FROM agents a WHERE a.node_id=n.id),'[]'),
 'relays',coalesce((SELECT jsonb_agg(jsonb_build_object('source',r.node_id,'target',r.target_id,'state',r.state,'updated',r.updated_at))
  FROM core_tcp_relays r WHERE (r.node_id=n.id OR r.target_id=n.id)
   AND EXISTS(SELECT FROM nodes s WHERE s.id=r.node_id AND s.project_id=$1)
   AND EXISTS(SELECT FROM nodes t WHERE t.id=r.target_id AND t.project_id=$1)),'[]'),
 'open_tasks',coalesce((SELECT jsonb_agg(jsonb_build_object('id',t.id,'kind',t.kind,'status',t.status) ORDER BY t.id)
  FROM agent_tasks t WHERE t.node_id=n.id AND t.status IN ('pending','leased','running')),'[]'),
 'groups',coalesce((SELECT jsonb_agg(id ORDER BY id) FROM groups),'[]'),
 'references',coalesce((SELECT jsonb_agg(to_jsonb(r) ORDER BY flow_id,slot,source,via) FROM refs r),'[]')
) FROM n`
