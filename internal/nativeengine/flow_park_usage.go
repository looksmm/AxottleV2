package nativeengine

import (
	"encoding/json"
	"net/http"
)

// Only the currently applied version, the writable graph, and a pending
// reconciliation reserve resources. Historical versions never create links.
const parkSourceSQL = `WITH docs AS (
 SELECT b.id AS flow_id,b.name,CASE WHEN b.active_version_id=v.id THEN 'active' ELSE 'draft' END AS source,
        v.graph_snapshot_json AS graph,v.compile_plan_id AS plan_id
 FROM connection_bundles b JOIN connection_bundle_versions v
   ON v.bundle_id=b.id AND v.id IN (b.active_version_id,b.draft_version_id)
 WHERE b.project_id=$1
 UNION ALL
 SELECT b.id,b.name,'pending',o.source_graph,o.plan_id
 FROM core_flow_apply_operations o JOIN connection_bundles b ON b.id=o.flow_id AND b.project_id=o.project_id
 WHERE o.project_id=$1 AND o.status='reconciliation_required'
), blocks AS (
 SELECT d.flow_id,d.name,d.source,x->>'type' AS kind,x->'data' AS data
 FROM docs d CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(d.graph->'blocks')='array'
 THEN d.graph->'blocks' ELSE '[]' END) x
 UNION ALL
 SELECT b.id,b.name,CASE WHEN g.version_id=b.active_version_id THEN 'active' ELSE 'draft' END,f.type,f.data_json
 FROM connection_bundles b JOIN flow_graphs g ON g.bundle_id=b.id
 JOIN flow_blocks f ON f.graph_id=g.id AND f.bundle_id=b.id
 WHERE b.project_id=$1 AND (g.version_id IS NULL OR g.version_id IN (b.active_version_id,b.draft_version_id))
), transit AS (
 SELECT g.id,g.name,x->>'type' AS kind,x->'data' AS data FROM node_groups g
 CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(g.graph_json->'blocks')='array'
 THEN g.graph_json->'blocks' ELSE '[]' END) x WHERE g.project_id=$1
)`

// Use the immutable compiled inventory for indirect applied references. A
// changed pool must not retroactively change who was published through it.
// Without a manifest a current indirect reference is only a possible match.
const parkUsageSQL = parkSourceSQL + `, manifests AS (
 SELECT d.flow_id,d.name,d.source,p.summary_json#>'{palette,resources}' AS resources
 FROM docs d JOIN flow_compile_plans p ON p.id=d.plan_id AND p.bundle_id=d.flow_id
 WHERE d.source IN ('active','pending') AND jsonb_typeof(p.summary_json#>'{palette,resources}')='object'
), resolved AS (
 SELECT flow_id,name,source,kind,data,false AS indirect FROM blocks
 UNION ALL
 SELECT b.flow_id,b.name,b.source,t.kind,t.data,true FROM blocks b
 JOIN transit t ON t.id=btrim(b.data->>'node_group_id') WHERE b.kind='transit_node'
), refs AS (
 SELECT flow_id,name,source,indirect,CASE WHEN kind='l4_relay' THEN 'ha:'||btrim(data->>'haproxy_resource_id')
 ELSE 'proxy:'||btrim(data->>'proxy_park_item_id') END AS resource
 FROM resolved WHERE kind IN ('l4_relay','external_proxy')
), expanded AS (
 SELECT * FROM refs
 UNION ALL
 SELECT r.flow_id,r.name,r.source,true,'ha:'||(m->>'instance_id') FROM refs r
 JOIN haproxy_park_resources h ON h.project_id=$1 AND h.kind='pool' AND 'ha:'||h.id=r.resource
 CROSS JOIN LATERAL jsonb_array_elements(h.spec_json#>'{pool,members}') m
), usage AS (
 SELECT flow_id,name,source,jsonb_object_keys(resources) AS resource FROM manifests
 UNION ALL
 SELECT r.flow_id,r.name,CASE WHEN r.indirect AND r.source='active' THEN 'unverified' ELSE r.source END,r.resource
 FROM expanded r WHERE NOT EXISTS (SELECT FROM manifests m WHERE m.flow_id=r.flow_id AND m.source=r.source)
), owned AS (
 SELECT 'ha:'||id AS resource FROM haproxy_park_resources WHERE project_id=$1
 UNION ALL SELECT 'proxy:'||id FROM proxy_park_items WHERE project_id=$1 AND archived_at IS NULL
), grouped AS (
 SELECT u.resource,u.flow_id,u.name,bool_or(source='active') AS active,bool_or(source='draft') AS draft,
 bool_or(source='pending') AS pending,bool_or(source='unverified') AS unverified
 FROM usage u JOIN owned o USING(resource) GROUP BY u.resource,u.flow_id,u.name
)
SELECT coalesce(jsonb_agg(to_jsonb(g) ORDER BY g.name,g.flow_id,g.resource),'[]'::jsonb) FROM grouped g`

func (a *APIPlane) parkUsage(w http.ResponseWriter, r *http.Request, project string) {
	var rows json.RawMessage
	if err := a.db.QueryRowContext(r.Context(), parkUsageSQL, project).Scan(&rows); err != nil {
		storageFailure(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": rows, "project_id": project})
}
