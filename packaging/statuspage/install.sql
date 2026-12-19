\set ON_ERROR_STOP on
-- Run as the database owner. The login axottle_status should have no
-- memberships and no access to the private monitoring schema.
BEGIN;
CREATE SCHEMA IF NOT EXISTS axottle_status;
REVOKE ALL ON SCHEMA axottle_status FROM PUBLIC;
CREATE OR REPLACE VIEW axottle_status.regions WITH (security_barrier=true) AS
SELECT upper(n.country_code) AS country, s.checked_at,
 CASE
  WHEN m.paused OR NOT m.collect OR s.checked_at IS NULL THEN 'unknown'
  WHEN s.checked_at < now() - interval '3 minutes' THEN 'unknown'
  WHEN NOT m.online OR m.last_heartbeat_at IS NULL OR m.last_heartbeat_at < now()-interval '2 minutes' THEN 'unknown'
  WHEN s.services='degraded' OR s.warp='degraded'
    OR s.incidents @> '[{"key":"listeners"}]' OR s.incidents @> '[{"key":"psiphon"}]' THEN 'down'
  WHEN s.services IS DISTINCT FROM 'healthy' OR s.warp NOT IN ('healthy','unassigned') THEN 'unknown'
  WHEN j.status IS DISTINCT FROM 'succeeded' OR j.created_at < now() - interval '12 minutes'
    OR jsonb_typeof(j.result_json->'targets') IS DISTINCT FROM 'array'
    OR jsonb_array_length(j.result_json->'targets')=0
    OR EXISTS (SELECT FROM jsonb_array_elements(j.result_json->'targets') t
       WHERE t->>'supported' IS DISTINCT FROM 'true' OR t->>'free' IS DISTINCT FROM 'false') THEN 'unknown'
  WHEN s.health='healthy' THEN 'up'
  -- Watch retains a confirmed path incident while a peer sample is missing.
  -- Require independent, fully successful HTTPS and tunnel readings before
  -- reporting this specific unknown state as reachable.
  WHEN s.health='unknown' AND s.incidents @> '[{"key":"availability"}]'
    AND NOT EXISTS (SELECT FROM jsonb_array_elements(s.incidents) i
                    WHERE coalesce(i->>'key','') NOT IN ('queue','availability'))
    AND paths.confirmed=2 THEN 'up'
  -- Read only confirmed incidents. A failed direction from a peer belongs
  -- to Watch, not to the availability of the entire destination country.
  WHEN s.health='degraded' AND jsonb_array_length(s.incidents)>0
    AND NOT EXISTS (SELECT FROM jsonb_array_elements(s.incidents) i
                    WHERE coalesce(i->>'key','') NOT IN ('queue','availability')) THEN
    CASE
      WHEN NOT s.incidents @> '[{"key":"availability"}]' THEN 'up'
      WHEN paths.outages=2 THEN 'down'
      WHEN paths.disrupted THEN 'partial'
      WHEN paths.unresolved THEN 'unknown'
      WHEN paths.reachable THEN 'up'
      ELSE 'unknown'
    END
  ELSE 'unknown'
 END AS state
FROM axottle_watch.managed m
JOIN public.nodes n ON n.id=m.id
LEFT JOIN axottle_watch.snapshot s ON s.node_id=m.id
LEFT JOIN LATERAL (
 SELECT count(*) FILTER (WHERE fresh AND alarm AND r->>'ok'='0') AS outages,
        count(*) FILTER (WHERE fresh AND NOT alarm AND r->>'code'='ok'
                         AND r->>'ok'=r->>'total' AND r->>'total' ~ '^[1-9][0-9]*$') AS confirmed,
        bool_or(fresh AND alarm) AS disrupted,
        bool_or(NOT fresh AND alarm) AS unresolved,
        bool_or(fresh AND r->>'code'='ok') AS reachable
 FROM (
   SELECT r, r @> '{"alarm":true}' AS alarm,
          NOT r @> '{"stale":true}' AND coalesce(r->>'total','0') <> '0' AS fresh
   FROM public.system_settings a
   CROSS JOIN LATERAL (VALUES (a.value_json#>'{sources,core}'),(a.value_json#>'{sources,xray}')) v(r)
   WHERE a.key='availability.v1.'||n.id
     AND a.value_json->>'project'=n.project_id AND a.value_json->>'agent'=m.agent_id
     AND a.value_json->>'ip'=coalesce(n.ip::text,'')
     AND a.value_json->>'host'=lower(trim(trailing '.' from coalesce(n.domain,'')))
     AND a.updated_at BETWEEN now()-interval '3 minutes' AND now()+interval '10 seconds'
 ) readings
) paths ON s.incidents @> '[{"key":"availability"}]'
LEFT JOIN LATERAL (
 SELECT a.status,a.created_at,a.result_json FROM public.agent_tasks a
 WHERE a.node_id=m.id AND a.agent_id=m.agent_id AND a.kind='listener.inspect'
 AND a.created_by='axottle-watch' AND a.finished_at IS NOT NULL
 ORDER BY a.created_at DESC LIMIT 1
) j ON true
WHERE n.country_code ~ '^[A-Za-z]{2}$';
REVOKE ALL ON axottle_status.regions FROM PUBLIC;
GRANT USAGE ON SCHEMA axottle_status TO axottle_status;
GRANT SELECT ON axottle_status.regions TO axottle_status;
COMMIT;
