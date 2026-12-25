\set ON_ERROR_STOP on
-- Only the current per-endpoint verdict crosses into Watch. No raw
-- inventory, API credentials, addresses, SSH banners or account details.
BEGIN;
CREATE OR REPLACE VIEW axottle_watch.probe_alerts WITH (security_barrier=true) AS
 SELECT p.id || '/' || n.id || ':' || (t->>'port') AS id,
 n.name,p.name AS provider,t->>'port' AS port,
 r->>'status' AS status, (r->>'ok')::int AS passed, (r->>'total')::int AS total,
 -- Older Core versions raised the IWTSY alert on the first failure.
 ((r->>'alert')::boolean AND coalesce((r->>'failures')::int,0)>=2) AS alert,
 (r->>'fresh')::bigint >= extract(epoch from now()) - (p.metadata_json->'policy'->>'interval')::int*60 - 120 AS recent,
 EXISTS(SELECT FROM public.node_suppressions s WHERE s.node_id=n.id AND s.state='active'
 AND s.revoked_at IS NULL AND (s.expires_at IS NULL OR s.expires_at>now())
   AND (s.suppress_health OR s.suppress_telegram)) AS muted,
 greatest((r->>'next')::bigint, (p.metadata_json->>'blocked_until')::bigint) AS next_check
 FROM public.external_probe_providers p
 JOIN axottle_watch.scope sc ON p.metadata_json->>'project'=sc.project_id
 CROSS JOIN LATERAL jsonb_array_elements(p.metadata_json->'policy'->'targets') t
 JOIN public.nodes n ON n.id=t->>'node_id' AND n.project_id=sc.project_id AND n.ip=t->>'address'
 CROSS JOIN LATERAL (SELECT p.metadata_json->'readings'->(n.id||':'||(t->>'port'))) s(r)
 WHERE p.status='enabled' AND p.id LIKE 'probe-v1-%' AND p.type IN ('iwtsy','latencylab')
 AND p.metadata_json->'policy' @> '{"enabled":true,"consent":true,"telegram":true}'
 AND (n.status='active' AND n.management_mode IN ('axottle_managed','agentless') OR n.status='imported' AND n.remnawave_node_id IS NOT NULL)
 AND r->>'status' IS NOT NULL;
GRANT SELECT ON axottle_watch.probe_alerts TO axottle_watch;
COMMIT;
