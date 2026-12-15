\set ON_ERROR_STOP on
-- Only the summary for the current project crosses into Watch.
BEGIN;
CREATE OR REPLACE VIEW axottle_watch.availability WITH (security_barrier=true) AS
 SELECT n.id, s.value_json->'signal' AS signal
 FROM public.nodes n
 JOIN axottle_watch.scope sc ON sc.project_id=n.project_id
 JOIN public.system_settings s ON s.key='availability.v1.'||n.id
 WHERE n.status='active' AND n.management_mode='axottle_managed'
 AND s.value_json->>'project'=sc.project_id
 AND s.value_json->>'ip'=coalesce(n.ip::text,'')
 AND s.value_json->>'host'=lower(trim(trailing '.' from coalesce(n.domain,'')))
 AND s.updated_at BETWEEN now()-interval '3 minutes' AND now()+interval '10 seconds';
GRANT SELECT ON axottle_watch.availability TO axottle_watch;
COMMIT;
