\set ON_ERROR_STOP on
-- Only the current published site on an enrolled node in Watch's project.
-- No access to installation payloads, private keys or arbitrary task output.
BEGIN;
CREATE OR REPLACE VIEW axottle_watch.sites WITH (security_barrier=true) AS
 SELECT DISTINCT ON (n.id) n.id AS node_id, d.id AS deployment_id,
   lower(trim(trailing '.' from d.domain)) AS domain, coalesce(n.ip,'') AS ip,
   coalesce(nullif(d.metadata_json->>'active_version',''),extract(epoch FROM d.last_deployed_at)::text) AS version,
   coalesce(nullif(d.metadata_json->>'native_index_sha256',''),
     CASE WHEN t.result_json->>'local_index_sha256' ~ '^[0-9a-fA-F]{64}$'
       THEN t.result_json->>'local_index_sha256' END, '') AS digest,
   -- Expose only usage and the presence of a PROXY header sent to Nginx.
   -- No REALITY settings or operator-supplied targets.
   (d.web_server='nginx' AND origin.active) AS selfsteal,
   CASE WHEN nullif(d.metadata_json->>'active_version','') IS NOT NULL AND EXISTS (
     SELECT FROM public.agents a WHERE a.node_id=m.id AND a.id=m.agent_id
       AND a.capabilities_json->'can_check_selfsteal'='true'::jsonb) THEN m.agent_id END AS origin_agent,
   (d.web_server='nginx' AND origin.proxy_header) AS proxy_header
 FROM axottle_watch.managed m
 JOIN public.nodes n ON n.id=m.id
 JOIN public.decoy_site_deployments d ON d.node_id=n.id
 CROSS JOIN LATERAL (
     SELECT count(*)>0 AS active,
       coalesce(bool_or(EXISTS (
         SELECT FROM jsonb_each(CASE WHEN jsonb_typeof(i#>'{streamSettings,realitySettings}')='object'
           THEN i#>'{streamSettings,realitySettings}' END) x
         WHERE lower(x.key)='xver' AND x.value<>'0'::jsonb
       )),false) AS proxy_header
     FROM public.node_config_contributions c
     JOIN public.connection_bundles b ON b.id=c.bundle_id AND b.project_id=n.project_id
       AND b.active_version_id=c.version_id AND b.status<>'archived' AND b.work_state<>'archived'
     CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(c.body_fragment_json->'inbounds')='array'
       THEN c.body_fragment_json->'inbounds' END) i
     WHERE c.node_id=m.id AND c.status='active' AND i#>>'{streamSettings,security}'='reality'
       AND coalesce(nullif(i#>>'{streamSettings,realitySettings,target}',''),i#>>'{streamSettings,realitySettings,dest}')='127.0.0.1:8443'
       AND (i#>'{streamSettings,realitySettings,serverNames}') ? lower(d.domain)
 ) origin
 LEFT JOIN public.agent_tasks t ON t.id=d.metadata_json->>'last_task_id'
   AND t.node_id=m.id AND t.agent_id=m.agent_id AND t.kind='decoy.verify' AND t.status='succeeded'
   AND t.result_json->>'deployment_id'=d.id AND t.result_json->>'drift_detected'='false'
   AND t.result_json->>'active_version'=d.metadata_json->>'active_version'
   AND t.finished_at>=d.last_deployed_at
 WHERE NOT m.paused AND d.enabled AND lower(d.domain)=lower(n.domain)
   AND d.deploy_status IN ('installed','deployed','verified','verification_limited')
   AND (d.last_deployed_at IS NOT NULL OR coalesce(d.metadata_json->>'active_version','')<>'')
 ORDER BY n.id,d.updated_at DESC,d.id;
GRANT SELECT ON axottle_watch.sites TO axottle_watch;
COMMIT;
