\set ON_ERROR_STOP on
-- Only fresh, explicitly requested alerts from this project's detector.
-- The service cannot read subscriber identifiers or other case evidence.
BEGIN;
CREATE OR REPLACE VIEW axottle_watch.abuse_alerts WITH (security_barrier=true) AS
 SELECT i.id, n.name, i.summary, i.opened_at
 FROM public.abuse_incidents i
 JOIN axottle_watch.managed n ON n.id=i.node_id
 JOIN public.abuse_policy p ON p.id=1
 WHERE i.detected_by='axottle-abuse' AND i.status='open' AND i.opened_at>now()-interval '1 hour'
   AND p.policy_json->'monitor_v1' @> '{"enabled":true,"telegram_alerts_enabled":true}'
   AND i.evidence_json @> '{"telegram":true}' AND NOT n.muted
   AND NOT EXISTS (SELECT FROM public.node_suppressions s WHERE s.node_id=n.id AND s.suppress_abuse
     AND s.state='active' AND s.revoked_at IS NULL AND (s.expires_at IS NULL OR s.expires_at>now()));
GRANT SELECT ON axottle_watch.abuse_alerts TO axottle_watch;
COMMIT;
