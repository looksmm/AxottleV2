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
       THEN t.result_json->>'local_index_sha256' END, '') AS digest
 FROM axottle_watch.managed m
 JOIN public.nodes n ON n.id=m.id
 JOIN public.decoy_site_deployments d ON d.node_id=n.id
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
