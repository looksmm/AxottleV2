-- One local, installation-wide snapshot. Use psql -XqAt -v ON_ERROR_STOP=1
-- -v hold_at=<Unix seconds>. Both copies must already contain the same ledger.
-- The timestamp controls only the hold calculation, not historical reconstruction.
WITH reversed_orders AS (
    SELECT order_id, sum(amount) AS total
    FROM public.franchise_reversals
    GROUP BY order_id
), sales AS (
    SELECT s.service, s.beneficiary, o.currency, o.amount::numeric AS charged, s.discount,
           CASE WHEN o.status = 'refunded' THEN o.amount ELSE coalesce(r.total, 0) END AS returned,
           s.partner_funded, s.share, s.basis_points,
           o.status = 'refund_check' OR
             (CASE WHEN s.partner_funded THEN coalesce(o.paid, o.delivered) ELSE o.delivered END)
               + s.delay_days * interval '24 hours' > to_timestamp(:'hold_at'::bigint) AS held,
           o.service = s.service AND o.amount > 0 AND
               coalesce(r.total, 0) BETWEEN 0 AND o.amount AND
               (NOT s.partner_funded OR s.share <= o.amount) AS valid
    FROM public.franchise_splits s
    JOIN public.franchise_orders o ON o.id = s.order_id
    LEFT JOIN reversed_orders r ON r.order_id = s.order_id
    WHERE s.beneficiary > 0 AND o.delivered IS NOT NULL
      AND o.status IN ('delivered', 'refunded', 'refund_check')
), earnings AS (
    -- As in serviceBalances, prorate after summing returns, then truncate per sale.
    SELECT service, beneficiary, currency, charged, discount, returned, held, valid,
           CASE WHEN partner_funded THEN div((charged - returned) * share, nullif(charged, 0))
                ELSE div((charged - returned) * basis_points, 10000) END AS earned
    FROM sales
), movements AS (
    SELECT service, beneficiary, currency, valid, true AS sale, charged, discount, returned, earned,
           CASE WHEN held THEN earned ELSE 0 END AS waiting,
           0::bigint AS reserved, 0::bigint AS paid, 0::bigint AS cancelled
    FROM earnings
    UNION ALL
    SELECT service, beneficiary, currency, amount > 0 AND state IN ('reserved', 'paid', 'cancelled'),
           false, 0, 0, 0, 0, 0,
           CASE WHEN state = 'reserved' THEN amount ELSE 0 END,
           CASE WHEN state = 'paid' THEN amount ELSE 0 END,
           CASE WHEN state = 'cancelled' THEN amount ELSE 0 END
    FROM public.franchise_payouts
    WHERE beneficiary > 0
), distribution AS (
    SELECT service COLLATE "C" AS service, beneficiary, currency COLLATE "C" AS currency,
           bool_and(valid IS TRUE) AS valid,
           count(*) FILTER (WHERE sale) AS orders,
           count(*) FILTER (WHERE NOT sale) AS payouts,
           sum(charged) AS charged, sum(discount) AS discount, sum(returned) AS returned,
           sum(earned) AS earned, sum(waiting) AS waiting, sum(reserved) AS reserved,
           sum(paid) AS paid, sum(cancelled) AS cancelled
    FROM movements
    GROUP BY 1, 2, 3
)
-- End of shared calculation. Only check_totals.py --local reads distribution directly.
, totals AS (
    SELECT currency, bool_and(valid) AS valid,
           sum(orders) AS orders, sum(payouts) AS payouts,
           sum(charged) AS charged, sum(discount) AS discount, sum(returned) AS returned,
           sum(earned) AS earned, sum(waiting) AS waiting, sum(reserved) AS reserved,
           sum(paid) AS paid, sum(cancelled) AS cancelled
    FROM distribution
    GROUP BY currency
)
-- Never include identifiers or arbitrary database strings in the result.
-- An empty or unsupported ledger yields no document, never a successful match.
SELECT json_build_object(
    'version', 1, 'hold_at', :'hold_at'::bigint,
    'currencies', json_agg(json_build_object(
        'currency', currency, 'orders', orders, 'payouts', payouts,
        'charged', charged, 'discount', discount, 'returned', returned,
        'platform', charged - returned - earned, 'earned', earned, 'waiting', waiting,
        'reserved', reserved, 'paid', paid, 'cancelled', cancelled,
        'available', earned - waiting - reserved - paid
    ) ORDER BY currency COLLATE "C")
)
FROM totals
HAVING bool_and(valid AND currency COLLATE "C" IN ('RUB', 'XTR'));
