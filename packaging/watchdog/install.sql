\set ON_ERROR_STOP on
-- Run as the Core database owner with -v project_id=... and a pre-created
-- unprivileged axottle_watch login. This installation serves ONE project.
BEGIN;
CREATE SCHEMA IF NOT EXISTS axottle_watch;
REVOKE ALL ON SCHEMA axottle_watch FROM PUBLIC;
CREATE TABLE IF NOT EXISTS axottle_watch.scope (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    project_id text NOT NULL
);
INSERT INTO axottle_watch.scope(project_id) VALUES (:'project_id')
ON CONFLICT (singleton) DO UPDATE SET project_id =
    CASE WHEN excluded.project_id = scope.project_id THEN scope.project_id END;

CREATE OR REPLACE VIEW axottle_watch.managed AS
SELECT n.id, n.name, a.id AS agent_id, a.last_heartbeat_at,
       coalesce(a.status='online',false) AS online,
       coalesce(n.monitoring_config_json->>'collect_service_status','true') <> 'false' AS collect,
       EXISTS (SELECT FROM public.node_suppressions s WHERE s.node_id=n.id AND s.state='active'
         AND (s.expires_at IS NULL OR s.expires_at>now()) AND s.suppress_health) AS paused,
       EXISTS (SELECT FROM public.node_suppressions s WHERE s.node_id=n.id AND s.state='active'
         AND (s.expires_at IS NULL OR s.expires_at>now()) AND s.suppress_telegram) AS muted,
       ARRAY(SELECT m.problem_key FROM public.health_incident_mutes m WHERE m.node_id=n.id) AS mutes
FROM public.nodes n
JOIN axottle_watch.scope sc ON sc.project_id=n.project_id
LEFT JOIN LATERAL (SELECT id,status,last_heartbeat_at FROM public.agents
  WHERE node_id=n.id ORDER BY last_heartbeat_at DESC NULLS LAST LIMIT 1) a ON true
WHERE n.status='active' AND n.management_mode='axottle_managed';

-- Bootstrap legacy installations once. A failed or missing service must never
-- disappear from the desired state just because a new sample reports it down.
CREATE TABLE IF NOT EXISTS axottle_watch.required_services (
    node_id text NOT NULL, name text NOT NULL, PRIMARY KEY(node_id,name)
);
INSERT INTO axottle_watch.required_services
SELECT n.id, s.name FROM axottle_watch.managed n JOIN public.node_services s
 ON s.node_id=n.id AND s.agent_id=n.agent_id
WHERE n.collect AND NOT n.paused AND s.ts > now()-interval '6 minutes' AND s.state='active'
 AND s.name IN ('docker:remnanode','docker.service','warp-svc.service','wg-quick@warp.service',
 'axottle-psiphon.service','fail2ban.service','crowdsec.service','ufw.service')
ON CONFLICT DO NOTHING;

-- No access to full Flow configs, credentials, command output or user tasks.
CREATE OR REPLACE VIEW axottle_watch.inventory AS
SELECT n.*,
  (SELECT jsonb_object_agg(s.name,jsonb_build_object('state',s.state,'at',s.ts))
   FROM public.node_services s WHERE s.node_id=n.id AND s.agent_id=n.agent_id) AS services,
  ARRAY(SELECT name FROM axottle_watch.required_services WHERE node_id=n.id
    UNION SELECT t.payload_json->>'service'||'.service' FROM public.agent_tasks t
    WHERE t.node_id=n.id AND t.status='succeeded' AND t.kind='security_services.install'
      AND t.payload_json->>'service' IN ('ufw','crowdsec','fail2ban')
    UNION SELECT d.web_server||'.service' FROM public.decoy_site_deployments d
    WHERE d.node_id=n.id AND d.enabled AND d.web_server IN ('nginx','caddy')
    UNION SELECT 'docker:remnanode' FROM public.agent_tasks t
    WHERE t.node_id=n.id AND t.status='succeeded' AND t.kind='remnanode.install'
      AND coalesce(t.payload_json->>'check_only','false')='false') AS required,
  coalesce((SELECT jsonb_build_array(jsonb_build_object('port',r.port::text,'listen',r.listen_ip,'network','tcp_relay',
      'relay',jsonb_build_object('listen_ip',r.listen_ip,'port',r.port,'target_ip',r.target_ip,'target_port',nullif((to_jsonb(r)->>'target_port')::int,443),'server_name',r.server_name,'limit',r.max_connections,'site',r.site,'backend',nullif(r.backend,'systemd'))))
    FROM public.core_tcp_relays r JOIN public.nodes m ON m.id=r.node_id
    WHERE r.node_id=n.id AND m.node_type='relay' AND r.state='verified'),
  (SELECT jsonb_agg(DISTINCT jsonb_build_object('port',i->>'port','listen',i->>'listen','network',i->'streamSettings'->>'network'))
   FROM public.node_config_contributions c CROSS JOIN LATERAL jsonb_array_elements(
     CASE WHEN jsonb_typeof(c.body_fragment_json->'inbounds')='array' THEN c.body_fragment_json->'inbounds' END) i
   WHERE c.node_id=n.id AND c.status='active')) AS inbounds,
  (SELECT jsonb_build_object('backend',coalesce(t.result_json->>'backend',t.payload_json->>'backend'),
       'interface',t.payload_json->>'interface','port',t.payload_json->>'port',
       'psiphon',t.payload_json->>'with_psiphon','psiphon_port',t.payload_json->>'psiphon_port')
   FROM public.agent_tasks t WHERE t.node_id=n.id AND t.kind='warp.install' AND t.status='succeeded'
     AND coalesce(t.payload_json->>'check_only','false')='false'
   ORDER BY t.created_at DESC LIMIT 1) AS warp,
  coalesce((SELECT t.kind FROM public.agent_tasks t WHERE t.node_id=n.id AND t.status='succeeded'
    AND t.kind IN ('warp.connect','warp.disconnect','warp.install')
    AND coalesce(t.payload_json->>'check_only','false')='false'
    ORDER BY t.created_at DESC LIMIT 1),'') AS warp_action,
  (SELECT jsonb_agg(jsonb_build_object('kind',t.kind,'status',t.status,'since',t.created_at) ORDER BY t.created_at)
   FROM public.agent_tasks t WHERE t.node_id=n.id AND t.created_by<>'axottle-watch'
    AND ((t.status='pending' AND t.created_at < now()-interval '10 minutes')
     OR (t.status IN ('running','leased') AND coalesce(t.lease_expires_at,t.updated_at+interval '30 minutes')
        < now()-interval '2 minutes'))) AS overdue,
  EXISTS (SELECT FROM public.agent_tasks t WHERE t.node_id=n.id AND t.created_by<>'axottle-watch'
    AND (t.status='pending' OR (t.status IN ('running','leased') AND
      coalesce(t.lease_expires_at,t.updated_at+interval '30 minutes')>now()))) AS busy
FROM axottle_watch.managed n;

CREATE OR REPLACE VIEW axottle_watch.jobs AS
SELECT id,node_id,kind,payload_json,status,created_by,created_at,finished_at,result_json,agent_id
FROM public.agent_tasks
WHERE created_by='axottle-watch' AND kind IN ('listener.inspect','warp.status','relay.inspect')
  AND node_id IN (SELECT id FROM axottle_watch.managed WHERE NOT paused)
  AND remnawave_connection_id IS NULL
WITH LOCAL CHECK OPTION;

CREATE TABLE IF NOT EXISTS axottle_watch.snapshot (
  node_id text PRIMARY KEY, checked_at timestamptz NOT NULL DEFAULT now(),
  health text NOT NULL, services text NOT NULL, warp text NOT NULL, incidents jsonb NOT NULL
);
ALTER TABLE axottle_watch.snapshot ADD COLUMN IF NOT EXISTS site_checks jsonb;
GRANT USAGE ON SCHEMA axottle_watch TO axottle_watch;
GRANT SELECT ON axottle_watch.inventory, axottle_watch.jobs TO axottle_watch;
GRANT INSERT (id,node_id,kind,payload_json,created_by) ON axottle_watch.jobs TO axottle_watch;
GRANT SELECT, INSERT, UPDATE, DELETE ON axottle_watch.snapshot TO axottle_watch;
COMMIT;

\ir policy.sql
\ir abuse.sql
\ir probes.sql
\ir telegram.sql

\ir availability.sql
\ir notification_filters.sql
\ir sites.sql
