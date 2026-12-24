CREATE TABLE IF NOT EXISTS franchise_services (
 id text PRIMARY KEY, project_id text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 revision bigint NOT NULL, draft jsonb NOT NULL, live jsonb, published bigint,
 bot_id bigint UNIQUE, username text NOT NULL DEFAULT '', running boolean NOT NULL DEFAULT false,
 cursor_id bigint NOT NULL DEFAULT 0, owner text, lease_until timestamptz, seen timestamptz, fault text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(), modified timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS franchise_project ON franchise_services(project_id);
CREATE TABLE IF NOT EXISTS franchise_partner_domains (
 host text PRIMARY KEY, service text NOT NULL REFERENCES franchise_services ON DELETE CASCADE,
 squad text NOT NULL, expires timestamptz NOT NULL
);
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
ALTER TABLE franchise_services ADD COLUMN IF NOT EXISTS media_fault text NOT NULL DEFAULT '';
ALTER TABLE franchise_services ADD COLUMN IF NOT EXISTS profile_hash text NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS franchise_replies(
 service text REFERENCES franchise_services ON DELETE CASCADE,
 update_id bigint, epoch bigint NOT NULL, payload jsonb NOT NULL,
 attempt int NOT NULL DEFAULT 0, due timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(service,update_id)
);
CREATE INDEX IF NOT EXISTS franchise_reply_due ON franchise_replies(due);
ALTER TABLE franchise_services ADD COLUMN IF NOT EXISTS deletion jsonb;

-- Credentials live only in secretstore. Neither the subscription renderer
-- nor the bot worker receives a reference to a merchant token.
CREATE TABLE IF NOT EXISTS franchise_merchants(
 service text REFERENCES franchise_services ON DELETE CASCADE,
 provider text NOT NULL CHECK(provider IN ('cardlink','rollypay','cryptobot')),
 shop text NOT NULL DEFAULT '', token_digest text NOT NULL,
 enabled boolean NOT NULL, updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(service,provider)
);
CREATE UNIQUE INDEX IF NOT EXISTS franchise_merchant_credential ON franchise_merchants(token_digest);
CREATE UNIQUE INDEX IF NOT EXISTS franchise_cardlink_shop ON franchise_merchants(shop) WHERE provider='cardlink';
CREATE TABLE IF NOT EXISTS franchise_store_sessions(
 service text REFERENCES franchise_services ON DELETE CASCADE,
 chat bigint NOT NULL, digest text UNIQUE NOT NULL, epoch bigint NOT NULL,
 expires timestamptz NOT NULL, PRIMARY KEY(service,chat)
);
ALTER TABLE franchise_store_sessions ADD COLUMN IF NOT EXISTS plan_id text NOT NULL DEFAULT '';
ALTER TABLE franchise_orders ADD COLUMN IF NOT EXISTS provider text;
ALTER TABLE franchise_orders ADD COLUMN IF NOT EXISTS external_id text;
ALTER TABLE franchise_orders ADD COLUMN IF NOT EXISTS invoice_url text;
ALTER TABLE franchise_orders ADD COLUMN IF NOT EXISTS client_request text;
ALTER TABLE franchise_orders ADD COLUMN IF NOT EXISTS checked_at timestamptz;
CREATE UNIQUE INDEX IF NOT EXISTS franchise_ext_receipt ON franchise_orders(service,provider,external_id) WHERE provider IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS franchise_request ON franchise_orders(service,chat,client_request) WHERE client_request IS NOT NULL;
CREATE INDEX IF NOT EXISTS franchise_invoice_due ON franchise_orders(retry) WHERE status IN ('invoiced','creating');
CREATE TABLE IF NOT EXISTS franchise_splits(
 order_id text PRIMARY KEY REFERENCES franchise_orders ON DELETE CASCADE,
 service text NOT NULL REFERENCES franchise_services ON DELETE CASCADE,
 beneficiary bigint NOT NULL, basis_points integer NOT NULL CHECK(basis_points BETWEEN 0 AND 10000),
 gross bigint NOT NULL, discount bigint NOT NULL CHECK(discount>=0),
 share bigint NOT NULL CHECK(share>=0), delay_days integer NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE franchise_splits ADD COLUMN IF NOT EXISTS used_promo boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS franchise_sales_by_owner ON franchise_splits(service,beneficiary,created_at);
CREATE TABLE IF NOT EXISTS franchise_payouts(
 id text PRIMARY KEY, service text NOT NULL REFERENCES franchise_services,
 beneficiary bigint NOT NULL, currency text NOT NULL CHECK(currency IN ('XTR','RUB')),
 amount bigint NOT NULL CHECK(amount>0), reference text NOT NULL, actor text NOT NULL,
 state text NOT NULL CHECK(state IN ('reserved','paid','cancelled')),
 created_at timestamptz NOT NULL DEFAULT now(), resolved_at timestamptz,
 UNIQUE(service,currency,reference)
);
CREATE TABLE IF NOT EXISTS franchise_reversals(
 order_id text NOT NULL REFERENCES franchise_splits,
 reference text NOT NULL, amount bigint NOT NULL CHECK(amount>0), actor text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(order_id,reference)
);

-- Browser logins are independent of checkout links and import credentials.
CREATE TABLE IF NOT EXISTS franchise_login (
 service text NOT NULL, chat bigint NOT NULL, digest text NOT NULL, epoch bigint NOT NULL,
 expires timestamptz NOT NULL, PRIMARY KEY(service,chat), UNIQUE(service,digest),
 FOREIGN KEY(service,chat) REFERENCES franchise_clients ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS franchise_sessions (
 digest text PRIMARY KEY, service text NOT NULL, chat bigint NOT NULL, epoch bigint NOT NULL,
 issued timestamptz NOT NULL DEFAULT now(), touched timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY(service,chat) REFERENCES franchise_clients ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS franchise_owner_sessions ON franchise_sessions(service,chat);
ALTER TABLE franchise_orders ADD COLUMN IF NOT EXISTS purchase jsonb;
ALTER TABLE franchise_orders ADD COLUMN IF NOT EXISTS allocation jsonb;
ALTER TABLE franchise_orders ADD COLUMN IF NOT EXISTS expires_at timestamptz;
ALTER TABLE franchise_clients ADD COLUMN IF NOT EXISTS extra_seats integer NOT NULL DEFAULT 0;


CREATE TABLE IF NOT EXISTS franchise_banners (
 service text NOT NULL REFERENCES franchise_services ON DELETE CASCADE,
 digest text NOT NULL, content bytea NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(service,digest)
);

CREATE TABLE IF NOT EXISTS franchise_gifts(
 service text, chat bigint, digest text UNIQUE NOT NULL, epoch bigint NOT NULL, expires timestamptz NOT NULL,
 PRIMARY KEY(service,chat), FOREIGN KEY(service,chat) REFERENCES franchise_clients ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS franchise_access_remote ON franchise_access(service,remote_id);

ALTER TABLE franchise_orders ADD COLUMN IF NOT EXISTS poll_until timestamptz;
CREATE TABLE IF NOT EXISTS franchise_key_confirmations(
 service text, chat bigint, slot text, epoch bigint NOT NULL, digest text NOT NULL,
 key_hash text NOT NULL, device_hash text NOT NULL, expires timestamptz NOT NULL,
 PRIMARY KEY(service,chat,slot),
 FOREIGN KEY(service,chat,slot) REFERENCES franchise_access ON DELETE CASCADE
);

ALTER TABLE franchise_orders ADD COLUMN IF NOT EXISTS cancel_requested boolean NOT NULL DEFAULT false;
ALTER TABLE franchise_orders ADD COLUMN IF NOT EXISTS closed_at timestamptz;
CREATE INDEX IF NOT EXISTS franchise_closed_due ON franchise_orders(retry) WHERE status='closed';

-- Pre-existing settlements retain the old return and hold rules.
ALTER TABLE franchise_splits ADD COLUMN IF NOT EXISTS partner_funded boolean NOT NULL DEFAULT false;
ALTER TABLE franchise_splits ADD COLUMN IF NOT EXISTS promo_code text NOT NULL DEFAULT '';
ALTER TABLE franchise_payouts ADD COLUMN IF NOT EXISTS contact text NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS franchise_promos (
 service text NOT NULL REFERENCES franchise_services ON DELETE CASCADE,
 beneficiary bigint NOT NULL CHECK(beneficiary>0),
 code text NOT NULL CHECK(code ~ '^[A-Z0-9_-]{1,32}$'),
 percent integer NOT NULL CHECK(percent BETWEEN 1 AND 99),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(service,beneficiary,code)
);

ALTER TABLE franchise_promos ADD COLUMN IF NOT EXISTS enabled boolean NOT NULL DEFAULT true;
CREATE TABLE IF NOT EXISTS franchise_partner_dialogs (
 service text PRIMARY KEY, chat bigint NOT NULL, epoch bigint NOT NULL,
 draft jsonb NOT NULL, expires timestamptz NOT NULL,
 FOREIGN KEY(service,chat) REFERENCES franchise_clients ON DELETE CASCADE
);

-- A historical "joined" may be an imported record or a callback, not /start.
ALTER TABLE franchise_clients ADD COLUMN IF NOT EXISTS started_at timestamptz;
ALTER TABLE franchise_clients ADD COLUMN IF NOT EXISTS first_name text NOT NULL DEFAULT '';
ALTER TABLE franchise_clients ADD COLUMN IF NOT EXISTS mute_reminders boolean NOT NULL DEFAULT false;
-- NULL requires a silent initial inventory on upgrade. Newly registered users
-- start with an empty inventory so even their first device triggers a notice.
ALTER TABLE franchise_clients ADD COLUMN IF NOT EXISTS known_devices jsonb;
ALTER TABLE franchise_clients ALTER COLUMN known_devices SET DEFAULT '[]';
UPDATE franchise_clients c SET known_devices='[]' WHERE known_devices IS NULL
 AND NOT EXISTS (SELECT FROM franchise_access a WHERE a.service=c.service AND a.chat=c.chat);
CREATE INDEX IF NOT EXISTS franchise_invited ON franchise_clients(service,ref) WHERE ref IS NOT NULL;
ALTER TABLE franchise_services ADD COLUMN IF NOT EXISTS devices_due timestamptz NOT NULL DEFAULT now();
ALTER TABLE franchise_services ADD COLUMN IF NOT EXISTS device_hook boolean NOT NULL DEFAULT false;
CREATE TABLE IF NOT EXISTS franchise_notices (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 service text NOT NULL, chat bigint NOT NULL, kind text NOT NULL, source text NOT NULL,
 data jsonb NOT NULL DEFAULT '{}', due timestamptz NOT NULL DEFAULT now(),
 created timestamptz NOT NULL DEFAULT now(), attempted timestamptz, state text NOT NULL DEFAULT 'pending',
 FOREIGN KEY(service,chat) REFERENCES franchise_clients ON DELETE CASCADE,
 UNIQUE(service,chat,kind,source)
);
ALTER TABLE franchise_notices ADD COLUMN IF NOT EXISTS cycle timestamptz;
CREATE INDEX IF NOT EXISTS franchise_notice_due ON franchise_notices(due,id) WHERE state='pending';
CREATE INDEX IF NOT EXISTS franchise_notice_history ON franchise_notices(created) WHERE source<>'timer';

-- One credit per delivered invoice, independent of the merchant's share.
CREATE TABLE IF NOT EXISTS franchise_referrals (
 order_id text PRIMARY KEY REFERENCES franchise_orders ON DELETE CASCADE,
 service text NOT NULL, payer bigint NOT NULL, recipient bigint NOT NULL,
 percent integer NOT NULL CHECK(percent BETWEEN 0 AND 100),
 days integer NOT NULL CHECK(days BETWEEN 0 AND 365), targets jsonb,
 granted timestamptz, retry timestamptz NOT NULL DEFAULT now(),
 CHECK(payer<>recipient),
 FOREIGN KEY(service,payer) REFERENCES franchise_clients ON DELETE CASCADE,
 FOREIGN KEY(service,recipient) REFERENCES franchise_clients ON DELETE CASCADE
);
CREATE UNIQUE INDEX IF NOT EXISTS franchise_ref_days ON franchise_referrals(service,payer) WHERE days>0;
CREATE INDEX IF NOT EXISTS franchise_ref_balance ON franchise_referrals(service,recipient);
CREATE INDEX IF NOT EXISTS franchise_ref_due ON franchise_referrals(retry) WHERE days>0 AND granted IS NULL;

ALTER TABLE franchise_clients ADD COLUMN IF NOT EXISTS username text NOT NULL DEFAULT '';
ALTER TABLE franchise_clients ADD COLUMN IF NOT EXISTS banned boolean NOT NULL DEFAULT false;
ALTER TABLE franchise_clients ADD COLUMN IF NOT EXISTS blocked boolean NOT NULL DEFAULT false;
ALTER TABLE franchise_clients ADD COLUMN IF NOT EXISTS mute_mail boolean NOT NULL DEFAULT false;
ALTER TABLE franchise_clients ADD COLUMN IF NOT EXISTS personal_rate integer CHECK(personal_rate BETWEEN 0 AND 100);
ALTER TABLE franchise_clients ADD COLUMN IF NOT EXISTS pending_action text NOT NULL DEFAULT '';
ALTER TABLE franchise_access ADD COLUMN IF NOT EXISTS vpn_seen timestamptz;
ALTER TABLE franchise_access ADD COLUMN IF NOT EXISTS synced timestamptz;
ALTER TABLE franchise_access ADD COLUMN IF NOT EXISTS remote_status text;
CREATE INDEX IF NOT EXISTS franchise_invited ON franchise_clients(service,ref) WHERE ref IS NOT NULL;
CREATE TABLE IF NOT EXISTS franchise_adjustments (
 service text, chat bigint, request text, amount bigint NOT NULL, actor text NOT NULL, reason text NOT NULL,
 at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(service,request),
 FOREIGN KEY(service,chat) REFERENCES franchise_clients ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS franchise_adjustments_client ON franchise_adjustments(service,chat);
CREATE TABLE IF NOT EXISTS franchise_opening (
 service text, chat bigint, id text UNIQUE NOT NULL, cutoff timestamptz NOT NULL,
 days int NOT NULL CHECK(days BETWEEN 0 AND 365), targets jsonb, granted timestamptz,
 retry timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(service,chat),
 FOREIGN KEY(service,chat) REFERENCES franchise_clients ON DELETE CASCADE
);
-- The original reward, money and saved dates are immutable during review.
-- Version each decision so a retry that goes back to review invalidates old forms.
CREATE TABLE IF NOT EXISTS franchise_day_reviews (
 service text, chat bigint, reward text, revision integer CHECK(revision>0),
 action text NOT NULL CHECK(action IN ('confirmDays','cancelDays','retryDays')),
 actor text NOT NULL, reason text NOT NULL, at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(service,chat,reward,revision),
 FOREIGN KEY(service,chat) REFERENCES franchise_clients ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS franchise_channel (
 service text PRIMARY KEY REFERENCES franchise_services ON DELETE CASCADE,
 version text NOT NULL, mode text NOT NULL, channel bigint NOT NULL, handle text NOT NULL,
 title text NOT NULL, prompt text NOT NULL, fault boolean NOT NULL DEFAULT false
);
CREATE TABLE IF NOT EXISTS franchise_pairing (
 service text REFERENCES franchise_services ON DELETE CASCADE, actor text, digest text,
 expires timestamptz NOT NULL, chat bigint, PRIMARY KEY(service,actor)
);
CREATE TABLE IF NOT EXISTS franchise_campaigns (
 id text PRIMARY KEY, service text NOT NULL REFERENCES franchise_services ON DELETE CASCADE,
 actor text NOT NULL, spec jsonb NOT NULL, state text NOT NULL, created timestamptz NOT NULL DEFAULT now(),
 matched int NOT NULL DEFAULT 0, missing int NOT NULL DEFAULT 0, UNIQUE(service,id)
);
CREATE INDEX IF NOT EXISTS franchise_campaign_list ON franchise_campaigns(service,created DESC);
CREATE TABLE IF NOT EXISTS franchise_recipients (
 service text NOT NULL, campaign text, chat bigint, state text NOT NULL DEFAULT 'pending',
 due timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(campaign,chat),
 FOREIGN KEY(service,campaign) REFERENCES franchise_campaigns(service,id) ON DELETE CASCADE,
 FOREIGN KEY(service,chat) REFERENCES franchise_clients ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS franchise_mail_queue ON franchise_recipients(service,due,campaign,chat) WHERE state='pending';
CREATE UNIQUE INDEX IF NOT EXISTS franchise_one_sender ON franchise_recipients(service) WHERE state='sending';

-- Workspace restores go to axottle_restore_<24 hex>. Never revive a login,
-- a link or an unfinished partner confirmation from the time of the dump.
-- Init runs before the workers start, under the schema transaction lock.
-- Include the destination in the marker because archives can be nested.
DO $restore$
BEGIN
 IF current_database() ~ '^axottle_restore_[a-f0-9]{24}$' THEN
   CREATE TABLE IF NOT EXISTS franchise_restore_resets (
     database_name name NOT NULL, database_oid oid NOT NULL, applied_at timestamptz NOT NULL DEFAULT now(),
     PRIMARY KEY(database_name, database_oid)
   );
   INSERT INTO franchise_restore_resets(database_name, database_oid)
   SELECT datname, oid FROM pg_database WHERE datname=current_database()
   ON CONFLICT DO NOTHING;
   IF FOUND THEN
     DELETE FROM franchise_sessions;
     DELETE FROM franchise_login;
     DELETE FROM franchise_store_sessions;
     DELETE FROM franchise_gifts;
     DELETE FROM franchise_key_confirmations;
     DELETE FROM franchise_partner_dialogs;
     DELETE FROM franchise_pairing;
     DELETE FROM franchise_campaigns WHERE state='preview';
     UPDATE franchise_campaigns SET state='paused' WHERE state='running';
     UPDATE franchise_recipients SET state='unknown' WHERE state='sending';
     UPDATE franchise_notices SET state='skipped',attempted=now() WHERE state IN ('pending','sending');
   END IF;
 END IF;
END
$restore$;
