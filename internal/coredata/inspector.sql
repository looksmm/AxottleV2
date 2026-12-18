CREATE TABLE IF NOT EXISTS core_rw_schedule (
    connection_id text PRIMARY KEY REFERENCES remnawave_connections(id) ON DELETE CASCADE,
    enabled boolean NOT NULL DEFAULT false,
    next_at timestamptz,
    -- A claim is committed before making an external call. A retry from the
    -- same version can never repeat a Compose restart or a database restore.
    claimed_until timestamptz,
    last_operation text NOT NULL DEFAULT '',
    outcome text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS core_rw_schedule_due ON core_rw_schedule (next_at) WHERE enabled;
