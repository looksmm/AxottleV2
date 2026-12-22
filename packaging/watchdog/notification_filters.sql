\set ON_ERROR_STOP on
-- Optional, after availability.sql and probes.sql. Run as the database
-- owner. An older Watch keeps using the unfiltered summary views.
BEGIN;

-- This helper stays private. No reason, author, API key, host or provider
-- configuration is returned to the service login.
CREATE OR REPLACE VIEW axottle_watch.notification_rules WITH (security_barrier=true) AS
 SELECT n.id, jsonb_agg(jsonb_build_object(
   'source',f->>'source','port',f->'port','site_id',f->>'site_id','region',f->>'region'
 )) AS rules
 FROM axottle_watch.scope sc
 JOIN public.nodes n ON n.project_id=sc.project_id
 JOIN public.system_settings s ON s.key='notification_mutes.v1.'||n.id
   AND s.value_json->>'project'=sc.project_id AND s.value_json->>'node_id'=n.id
 CROSS JOIN LATERAL jsonb_array_elements(s.value_json->'rules') f
 WHERE f->'expires_at'='null'::jsonb OR (f->>'expires_at')::timestamptz>now()
 GROUP BY n.id;

-- Keep the existing eligibility, target, relay identity and freshness
-- checks. Only the result fields needed to identify an alarm are shared.
CREATE OR REPLACE VIEW axottle_watch.notification_sources WITH (security_barrier=true) AS
 SELECT a.id,a.signal,m.rules,s.value_json#>>'{relay,port}' AS relay_port,
   (SELECT jsonb_object_agg(k,jsonb_build_object(
     'at',v->'at','ok',v->'ok','total',v->'total','alarm',v->'alarm',
     'stale',v->'stale','failed',v->'failed','passed',v->'passed',
     'code',v->'code','flows',v->'flows'))
    FROM jsonb_each(s.value_json->'sources') AS r(k,v)
    WHERE k IN ('core','xray') OR EXISTS (
      SELECT FROM axottle_watch.managed peer WHERE peer.id=k AND peer.id<>a.id
    )) AS sources
 FROM axottle_watch.availability a
 JOIN public.system_settings s ON s.key='availability.v1.'||a.id
 LEFT JOIN axottle_watch.notification_rules m ON m.id=a.id;

-- Use the same row as the legacy verdict so a refresh cannot pair a
-- percentage with results from an earlier measurement.
CREATE OR REPLACE VIEW axottle_watch.notification_probes WITH (security_barrier=true) AS
 SELECT a.*,p.type AS source,m.rules,
   CASE WHEN r->'at'=r->'fresh' AND (r->>'at')::bigint<=extract(epoch FROM now())+10
     AND NOT EXISTS (SELECT FROM jsonb_array_elements(r->'sites') v
                       WHERE jsonb_typeof(v->'ok') IS DISTINCT FROM 'boolean')
     THEN r->'complete' END AS complete,
   (SELECT jsonb_agg(jsonb_build_object(
      'id',v->'id','name',v->'name','ok',v->'ok','region',v->'region'))
    FROM jsonb_array_elements(r->'sites') v) AS sites
 FROM axottle_watch.probe_alerts a
 JOIN public.external_probe_providers p ON p.id=split_part(a.id,'/',1)
 JOIN axottle_watch.scope sc ON p.metadata_json->>'project'=sc.project_id
 JOIN public.nodes n ON n.project_id=sc.project_id
   AND n.id=split_part(split_part(a.id,'/',2),':',1)
 CROSS JOIN LATERAL (SELECT p.metadata_json->'readings'->(n.id||':'||a.port)) AS data(r)
 LEFT JOIN axottle_watch.notification_rules m ON m.id=n.id
 WHERE a.id=p.id||'/'||n.id||':'||a.port;

GRANT SELECT ON axottle_watch.notification_sources, axottle_watch.notification_probes TO axottle_watch;
COMMIT;
