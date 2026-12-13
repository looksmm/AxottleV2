\set ON_ERROR_STOP on
-- Run as the owner after installing the scoped Watch views. Keep unrelated
-- system settings and audit rows inaccessible to the service login.
BEGIN;
CREATE OR REPLACE VIEW axottle_watch.policy WITH (security_barrier=true) AS
 SELECT coalesce((SELECT value_json FROM public.system_settings WHERE key='health.settings'),'{}'::jsonb) AS value_json;
CREATE TABLE IF NOT EXISTS axottle_watch.runtime (
 singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
 value_json jsonb NOT NULL DEFAULT '{}', updated_at timestamptz NOT NULL DEFAULT 'epoch'
);
INSERT INTO axottle_watch.runtime(singleton) VALUES(true) ON CONFLICT DO NOTHING;
GRANT SELECT ON axottle_watch.policy TO axottle_watch;
GRANT SELECT(singleton),UPDATE(value_json,updated_at) ON axottle_watch.runtime TO axottle_watch;

-- Record transitions within the same transaction as the snapshot. No task
-- payloads, network settings or diagnostic output are copied to the journal.
CREATE OR REPLACE FUNCTION axottle_watch.audit_change() RETURNS trigger
 LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
 IF TG_OP='UPDATE' AND NEW.incidents IS NOT DISTINCT FROM OLD.incidents THEN RETURN NULL; END IF;
 IF TG_OP='INSERT' AND NEW.incidents='[]'::jsonb THEN RETURN NULL; END IF;
 INSERT INTO public.audit_log(actor_type,actor_id,action,resource_type,resource_id,resource_name,summary,status,metadata_json)
 SELECT 'system','axottle-watch','health.node.changed','node',m.id,m.name,
  'Изменился список инцидентов мониторинга','ok',
  jsonb_build_object('count',jsonb_array_length(NEW.incidents),'project_id',sc.project_id)
 FROM axottle_watch.managed m CROSS JOIN axottle_watch.scope sc WHERE m.id=NEW.node_id;
 RETURN NULL;
END $$;
REVOKE ALL ON FUNCTION axottle_watch.audit_change() FROM PUBLIC;
CREATE OR REPLACE TRIGGER audit_change AFTER INSERT OR UPDATE OF incidents ON axottle_watch.snapshot
 FOR EACH ROW EXECUTE FUNCTION axottle_watch.audit_change();
COMMIT;
