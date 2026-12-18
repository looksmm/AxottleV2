-- Additive migration shared by installations with a legacy ledger and fresh installs.
CREATE TABLE core_mcp_access (
 id text PRIMARY KEY, admin_id text NOT NULL REFERENCES admins(id) ON DELETE CASCADE,
 project_id text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 label text NOT NULL, token_hash text NOT NULL UNIQUE,
 created_at timestamptz NOT NULL DEFAULT now(), expires_at timestamptz NOT NULL,
 last_used_at timestamptz, revoked_at timestamptz
);
CREATE INDEX core_mcp_owner ON core_mcp_access(admin_id,project_id);
CREATE TABLE core_telegram_binding (
 admin_id text PRIMARY KEY REFERENCES admins(id) ON DELETE CASCADE,
 client_id text NOT NULL, subject text NOT NULL, verified_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(client_id,subject)
);
CREATE TABLE core_archives (
 id text PRIMARY KEY, created_at timestamptz NOT NULL DEFAULT now(),
 size_bytes bigint NOT NULL, sha256 text NOT NULL, restored_db text, restored_at timestamptz
);
CREATE TABLE core_enrollment_batches (
 token_id text PRIMARY KEY REFERENCES agent_enrollment_tokens(id) ON DELETE CASCADE,
 batch_id text NOT NULL, admin_id text NOT NULL
);
CREATE INDEX core_enrollment_batch ON core_enrollment_batches(batch_id);
