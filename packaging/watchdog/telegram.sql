\set ON_ERROR_STOP on
BEGIN;
-- One encrypted connection for this Watch installation. Only Core writes it.
CREATE TABLE IF NOT EXISTS axottle_watch.telegram (
 singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
 revision text NOT NULL,
 payload bytea NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS axottle_watch.telegram_attempts (
 at timestamptz NOT NULL DEFAULT clock_timestamp(),
 revision text NOT NULL CHECK (length(revision)<=64),
 recipient smallint NOT NULL CHECK(recipient BETWEEN 1 AND 5),
 test boolean NOT NULL DEFAULT false,
 result text NOT NULL CHECK (result IN ('ok','transport','invalid_token','chat_rejected','unavailable','rate_limit','invalid_recipient'))
);
CREATE INDEX IF NOT EXISTS telegram_attempts_at ON axottle_watch.telegram_attempts(at DESC);
GRANT SELECT ON axottle_watch.telegram TO axottle_watch;
GRANT INSERT(revision,recipient,result) ON axottle_watch.telegram_attempts TO axottle_watch;
CREATE OR REPLACE FUNCTION axottle_watch.prune_telegram() RETURNS trigger
 LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
 DELETE FROM axottle_watch.telegram_attempts WHERE at<now()-interval '30 days';
 RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION axottle_watch.prune_telegram() FROM PUBLIC;
CREATE OR REPLACE TRIGGER trim_attempts AFTER INSERT ON axottle_watch.telegram_attempts
 FOR EACH STATEMENT EXECUTE FUNCTION axottle_watch.prune_telegram();
COMMIT;
