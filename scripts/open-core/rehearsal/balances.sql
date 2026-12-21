-- Read with psql -XAt. Mirror serviceBalances in internal/franchise/business.go,
-- substituting the stored rehearsal cutoff for now() so a later restore compares
-- the same holds. RUB is in kopecks, XTR in Stars. No contacts or order IDs.
WITH scope AS (
    SELECT s.id AS service, p.created_at AS cutoff
    FROM public.franchise_services s JOIN public.projects p ON p.id = s.project_id
    WHERE p.id = 'rehearsal-ledger'
), sales AS (
    SELECT x.service, x.beneficiary, o.currency, o.amount AS charged, x.discount,
           CASE WHEN o.status = 'refunded' THEN o.amount ELSE coalesce(r.total, 0) END AS returned,
           CASE WHEN o.status = 'refunded' THEN 0
                WHEN x.partner_funded THEN
                    (o.amount - coalesce(r.total, 0)) * x.share / nullif(o.amount, 0)
                ELSE (o.amount - coalesce(r.total, 0)) * x.basis_points / 10000
           END AS earned,
           o.status = 'refund_check' OR
           (CASE WHEN x.partner_funded THEN coalesce(o.paid, o.delivered) ELSE o.delivered END)
               + x.delay_days * interval '24 hours' > sc.cutoff AS held
    FROM public.franchise_splits x
    JOIN public.franchise_orders o ON o.id = x.order_id AND o.service = x.service
    JOIN scope sc ON sc.service = x.service
    LEFT JOIN LATERAL (
        SELECT sum(amount)::bigint AS total FROM public.franchise_reversals WHERE order_id = o.id
    ) r ON true
    WHERE o.delivered IS NOT NULL AND o.status IN ('delivered', 'refunded', 'refund_check')
), movements AS (
    SELECT service, beneficiary, currency, charged, discount, returned, earned,
           CASE WHEN held THEN earned ELSE 0 END AS waiting,
           0::bigint AS reserved, 0::bigint AS paid, 0::bigint AS cancelled
    FROM sales
    UNION ALL
    SELECT p.service, p.beneficiary, p.currency, 0, 0, 0, 0, 0,
           CASE WHEN p.state = 'reserved' THEN p.amount ELSE 0 END,
           CASE WHEN p.state = 'paid' THEN p.amount ELSE 0 END,
           CASE WHEN p.state = 'cancelled' THEN p.amount ELSE 0 END
    FROM public.franchise_payouts p JOIN scope sc ON sc.service = p.service
), totals AS (
    SELECT service, beneficiary::text AS beneficiary, currency,
           sum(charged) AS charged, sum(discount) AS discount, sum(returned) AS returned,
           sum(charged - returned - earned) AS platform, sum(earned) AS earned,
           sum(waiting) AS waiting, sum(reserved) AS reserved, sum(paid) AS paid,
           sum(cancelled) AS cancelled,
           sum(earned) - sum(waiting) - sum(reserved) - sum(paid) AS available
    FROM movements
    WHERE beneficiary > 0
    GROUP BY service, beneficiary, currency
)
SELECT row_to_json(t) FROM totals t
ORDER BY t.service COLLATE "C", t.beneficiary::bigint, t.currency COLLATE "C";
