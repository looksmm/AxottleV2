-- Run once with psql -X -v ON_ERROR_STOP=1 after Core has created the schema.
-- All amounts are integer kopecks (RUB) or Stars (XTR).
BEGIN;
SET LOCAL search_path = pg_catalog;
SET LOCAL TIME ZONE 'UTC';
DO $guard$
BEGIN
    IF current_database()::text COLLATE "C" !~ '^axottle_rehearsal_[0-9a-fA-F]{16}$' THEN
        RAISE EXCEPTION 'This fixture requires a disposable Axottle rehearsal database';
    END IF;
    IF EXISTS (SELECT FROM public.franchise_services) THEN
        RAISE EXCEPTION 'This fixture requires an empty franchise directory';
    END IF;
END;
$guard$;

-- This project represents a snapshot of an existing ledger. Its creation
-- time is the permanent accounting cutoff used by balances.sql after restore.
INSERT INTO public.projects (id, name, created_at)
VALUES ('rehearsal-ledger', 'Restore rehearsal', now());

WITH owners (id, beneficiary) AS (
    VALUES ('north', 9000000000000001), ('south', 9000000000000002)
), configs AS (
    SELECT id, jsonb_build_object(
        'Name', 'Rehearsal ' || id,
        'Business', jsonb_build_object('Partner', beneficiary::text, 'Rate', 5000,
                                       'Hold', 7, 'MaxDiscount', 30),
        'Plans', jsonb_build_array(jsonb_build_object(
            'Name', 'Month', 'Days', 30, 'Devices', 3, 'Kopecks', 100000, 'Stars', 500))
    ) AS config
    FROM owners
)
INSERT INTO public.franchise_services (id, project_id, revision, draft, running)
SELECT id, 'rehearsal-ledger', 1, config, false FROM configs;

INSERT INTO public.franchise_clients (service, chat, joined)
SELECT id, (draft #>> '{Business,Partner}')::bigint + delta, now() - interval '45 days'
FROM public.franchise_services CROSS JOIN (VALUES (0), (100)) AS chats(delta)
WHERE project_id = 'rehearsal-ledger';

INSERT INTO public.franchise_promos (service, beneficiary, code, percent, created_at)
SELECT id, (draft #>> '{Business,Partner}')::bigint, 'REHEARSE10', 10, now() - interval '40 days'
FROM public.franchise_services WHERE project_id = 'rehearsal-ledger';

-- Both RUB promos cost the partner 100 RUB, preserving the platform's 500 RUB.
-- The two delayed orders distinguish payment-based holds from legacy delivery-based holds.
WITH sales (id, service, currency, gross, discount, status, paid_days, delivered_days) AS (
    VALUES
        ('north-promo',    'north', 'RUB', 100000, 10000, 'delivered',    20, 20),
        ('north-stars',    'north', 'XTR',    400,     0, 'delivered',    15, 15),
        ('north-refunded', 'north', 'XTR',    200,     0, 'refunded',     12, 12),
        ('north-check',    'north', 'XTR',    150,     0, 'refund_check',  9,  9),
        ('south-partial',  'south', 'RUB', 100000, 10000, 'delivered',    11, 11),
        ('south-delayed',  'south', 'RUB', 100000,     0, 'delivered',     8,  2),
        ('south-held',     'south', 'RUB', 100000,     0, 'delivered',     2,  2),
        ('south-full',     'south', 'RUB', 100000,     0, 'delivered',    12, 12),
        ('south-legacy',   'south', 'XTR',    300,     0, 'delivered',     8,  2),
        ('south-stars',    'south', 'XTR',    500,     0, 'delivered',    18, 18)
), terms AS (
    SELECT sale.*, (s.draft #>> '{Business,Partner}')::bigint AS beneficiary,
           now() - paid_days * interval '24 hours' AS paid_at,
           now() - delivered_days * interval '24 hours' + interval '5 minutes' AS delivered_at
    FROM sales sale JOIN public.franchise_services s ON s.id = sale.service
), orders AS (
    INSERT INTO public.franchise_orders
        (id, service, chat, plan, amount, currency, status, charge,
         created_at, paid, delivered, notice, provider, external_id)
    SELECT id, service, beneficiary + 100,
           jsonb_build_object('Name', 'Month', 'Days', 30, 'Devices', 3,
                              CASE currency WHEN 'RUB' THEN 'Kopecks' ELSE 'Stars' END, gross),
           gross - discount, currency, status, CASE WHEN currency = 'XTR' THEN id END,
           paid_at - interval '10 minutes', paid_at, delivered_at, delivered_at + interval '1 minute',
           CASE WHEN currency = 'RUB' THEN 'cardlink' END, CASE WHEN currency = 'RUB' THEN id END
    FROM terms
    RETURNING id
)
INSERT INTO public.franchise_splits
    (order_id, service, beneficiary, basis_points, gross, discount, share, delay_days,
     created_at, used_promo, partner_funded, promo_code)
SELECT id, service, beneficiary, 5000, gross, discount, gross / 2 - discount, 7,
       paid_at - interval '10 minutes', discount > 0, currency = 'RUB',
       CASE WHEN discount > 0 THEN 'REHEARSE10' ELSE '' END
FROM terms JOIN orders USING (id);

-- Aggregate the two partial returns before rounding the partner share down.
-- References are unique within each order. Reuse "first" in a different sale.
INSERT INTO public.franchise_reversals (order_id, reference, amount, actor, created_at)
VALUES ('south-partial', 'first', 4000, 'rehearsal-admin', now() - interval '9 days'),
       ('south-partial', 'second', 5001, 'rehearsal-admin', now() - interval '8 days'),
       ('south-full', 'first', 100000, 'rehearsal-admin', now() - interval '8 days');

-- Manual ledger entries need no Telegram contact or bot credentials.
WITH payouts (service, currency, amount, state, days_ago) AS (
    VALUES
        ('north', 'RUB', 10000, 'paid',      6),
        ('north', 'RUB',  5000, 'cancelled', 4),
        ('north', 'RUB', 15000, 'reserved',  1),
        ('north', 'XTR',    40, 'reserved',  1),
        ('south', 'RUB', 20000, 'paid',      3),
        ('south', 'RUB', 25000, 'cancelled', 0.5),
        ('south', 'XTR',   100, 'paid',      3),
        ('south', 'XTR',    50, 'cancelled', 2)
)
INSERT INTO public.franchise_payouts
    (id, service, beneficiary, currency, amount, reference, actor, state, created_at, resolved_at)
SELECT service || '-' || currency || '-' || state, service, (draft #>> '{Business,Partner}')::bigint,
       currency, amount, 'rehearsal-' || state, 'rehearsal-admin', state,
       now() - days_ago * interval '24 hours',
       CASE WHEN state <> 'reserved' THEN now() - days_ago * interval '24 hours' + interval '1 hour' END
FROM payouts JOIN public.franchise_services ON id = service;

-- A durable subscription and the short-lived authorizations next to it.
-- Only the former should still be usable on a recovered installation.
INSERT INTO public.franchise_access(service, chat, slot, remote_id, expires)
VALUES ('north', 9000000000000101, 'main', 7, now()+interval '30 days');
INSERT INTO public.franchise_sessions(service, chat, digest, epoch)
VALUES ('north', 9000000000000101, encode(sha256(convert_to(repeat('a',64),'UTF8')),'hex'), 1);
INSERT INTO public.franchise_login(service, chat, digest, epoch, expires)
VALUES ('north', 9000000000000101, encode(sha256(convert_to(repeat('A',20),'UTF8')),'hex'), 1, now()+interval '10 minutes');
INSERT INTO public.franchise_store_sessions(service, chat, digest, epoch, expires)
VALUES ('north', 9000000000000101, 'store', 1, now()+interval '10 minutes');
INSERT INTO public.franchise_gifts(service, chat, digest, epoch, expires)
VALUES ('north', 9000000000000101, 'gift', 1, now()+interval '24 hours');
INSERT INTO public.franchise_key_confirmations(service, chat, slot, epoch, digest, key_hash, device_hash, expires)
VALUES ('north', 9000000000000101, 'main', 1, 'confirm', 'key', 'device', now()+interval '5 minutes');
COMMIT;
