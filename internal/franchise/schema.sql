CREATE TABLE IF NOT EXISTS franchise_services (
 id text PRIMARY KEY, project_id text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 revision bigint NOT NULL, draft jsonb NOT NULL, live jsonb, published bigint,
 bot_id bigint UNIQUE, username text NOT NULL DEFAULT '', running boolean NOT NULL DEFAULT false,
 cursor_id bigint NOT NULL DEFAULT 0, owner text, lease_until timestamptz, seen timestamptz, fault text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(), modified timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS franchise_project ON franchise_services(project_id);
CREATE TABLE IF NOT EXISTS franchise_history(
 service text REFERENCES franchise_services ON DELETE CASCADE, revision bigint, actor text NOT NULL,
 config jsonb NOT NULL, action text NOT NULL, at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(service, revision)
);
CREATE TABLE IF NOT EXISTS franchise_claims(
 resource text PRIMARY KEY, service text NOT NULL REFERENCES franchise_services ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS franchise_clients (
 service text REFERENCES franchise_services ON DELETE CASCADE, chat bigint, joined timestamptz NOT NULL DEFAULT now(),
 seen timestamptz NOT NULL DEFAULT now(), ref bigint, PRIMARY KEY(service, chat)
);
CREATE TABLE IF NOT EXISTS franchise_orders (
 id text PRIMARY KEY, service text NOT NULL, chat bigint NOT NULL, plan jsonb NOT NULL,
 amount bigint NOT NULL, currency text NOT NULL, status text NOT NULL, charge text,
 created_at timestamptz NOT NULL DEFAULT now(), paid timestamptz, delivered timestamptz,
 target timestamptz, attempt int NOT NULL DEFAULT 0, retry timestamptz NOT NULL DEFAULT now(),
 notice timestamptz, detail text NOT NULL DEFAULT '',
 UNIQUE(service,charge), FOREIGN KEY(service,chat) REFERENCES franchise_clients ON DELETE CASCADE
);
CREATE UNIQUE INDEX IF NOT EXISTS franchise_once_trial ON franchise_orders(service,chat) WHERE currency='TRIAL';
CREATE INDEX IF NOT EXISTS franchise_order_list ON franchise_orders(service,chat,created_at);
CREATE TABLE IF NOT EXISTS franchise_access(
 service text, chat bigint, slot text, remote_id bigint NOT NULL, expires timestamptz NOT NULL,
 PRIMARY KEY(service,chat,slot), FOREIGN KEY(service,chat) REFERENCES franchise_clients ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS franchise_events(
 service text REFERENCES franchise_services ON DELETE CASCADE, update_id bigint, at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(service,update_id)
);
CREATE TABLE IF NOT EXISTS franchise_setup (
 service text REFERENCES franchise_services ON DELETE CASCADE,
 connection text, page text NOT NULL DEFAULT '', squad text NOT NULL DEFAULT '',
 PRIMARY KEY(service,connection)
);
-- A service cannot change its bot identity. URLs and Telegram credentials
-- are never used as cache keys. Store the returned largest photo size.
CREATE TABLE IF NOT EXISTS franchise_photos(
 service text REFERENCES franchise_services ON DELETE CASCADE,
 source_hash text NOT NULL, file_id text NOT NULL, unique_id text NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(service,source_hash)
);
ALTER TABLE franchise_services ADD COLUMN IF NOT EXISTS send_after timestamptz;
CREATE TABLE IF NOT EXISTS franchise_replies(
 service text REFERENCES franchise_services ON DELETE CASCADE,
 update_id bigint, epoch bigint NOT NULL, payload jsonb NOT NULL,
 attempt int NOT NULL DEFAULT 0, due timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(service,update_id)
);
CREATE INDEX IF NOT EXISTS franchise_reply_due ON franchise_replies(due);
ALTER TABLE franchise_services ADD COLUMN IF NOT EXISTS deletion jsonb;
