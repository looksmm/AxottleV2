package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

// The payer is locked by next. Delivery, the credit and its notification
// commit together. Historical purchases count for first-purchase eligibility.
func finishDelivery(ctx context.Context, tx *sql.Tx, o order) error {
	rules := o.Live.notifications()
	_, err := tx.ExecContext(ctx, `WITH done AS (
 UPDATE franchise_orders SET status='delivered',delivered=now(),attempt=0,detail='',retry=now()
 WHERE id=$1 AND status='paid' RETURNING id,service,chat,amount,currency,paid
 ), added AS (
 INSERT INTO franchise_referrals(order_id,service,payer,recipient,percent,days)
 SELECT o.id,c.service,c.chat,c.ref,coalesce(parent.personal_rate,$2),CASE WHEN NOT EXISTS(
  SELECT FROM franchise_orders p WHERE p.service=c.service AND p.chat=c.chat AND p.id<>o.id
  AND p.delivered IS NOT NULL AND p.amount>0) THEN $3::integer ELSE 0 END
 FROM done o JOIN franchise_clients c USING(service,chat)
 JOIN franchise_clients parent ON parent.service=c.service AND parent.chat=c.ref AND parent.chat<>c.chat
 WHERE o.amount>0 AND o.currency='RUB' AND NOT parent.banned AND (coalesce(parent.personal_rate,$2::integer)>0 OR $3::integer>0)
 AND NOT EXISTS(SELECT FROM franchise_opening b WHERE b.service=c.service AND b.chat=c.ref AND o.paid<=b.cutoff)
 ON CONFLICT(order_id) DO NOTHING RETURNING *)
 INSERT INTO franchise_notices(service,chat,kind,source)
 SELECT a.service,a.recipient,'credit',a.order_id FROM added a JOIN done d ON d.id=a.order_id
 WHERE (d.amount*a.percent)/100>0 ON CONFLICT DO NOTHING`, o.ID, rules.percent, rules.days)
	return err
}

// Always deduct registered reversals before rounding the original percentage.
const referralLedger = `SELECT r.*,net.paid,net.paid*r.percent/100 AS credit
 FROM franchise_referrals r JOIN franchise_orders o ON o.id=r.order_id
 CROSS JOIN LATERAL (SELECT greatest(0,o.amount-coalesce(
 (SELECT sum(v.amount) FROM franchise_reversals v WHERE v.order_id=o.id),0))::bigint AS paid) net
 WHERE o.status='delivered'
 UNION ALL SELECT id,service,NULL::bigint,chat,0,days,targets,granted,retry,1::bigint,0::bigint FROM franchise_opening`

func referralSummary(ctx context.Context, tx *sql.Tx, id string, chat int64, c Config) (string, error) {
	var users, trials, purchases, balance int64
	rules := c.notifications()
	err := tx.QueryRowContext(ctx, `SELECT count(*),
 count(*) FILTER(WHERE EXISTS(SELECT FROM franchise_orders o WHERE o.service=c.service AND o.chat=c.chat AND o.status='delivered' AND o.currency='TRIAL')),
 coalesce(sum((SELECT count(*) FROM franchise_orders o WHERE o.service=c.service AND o.chat=c.chat AND o.status='delivered' AND o.amount>0
 AND coalesce(o.purchase->>'Kind','subscription')='subscription')),0),
 `+strings.ReplaceAll(balanceSQL, "$3", "$2")+`,
 (SELECT CASE WHEN banned THEN 0 ELSE coalesce(personal_rate,$3) END FROM franchise_clients WHERE service=$1 AND chat=$2)
 FROM franchise_clients c WHERE c.service=$1 AND c.ref=$2`, id, chat, rules.percent).Scan(&users, &trials, &purchases, &balance, &rules.percent)
	if err != nil {
		return "", err
	}
	text := fmt.Sprintf("Приглашено · %d\nАктивировали пробный период · %d\nПокупок подписки · %d\nРеферальный баланс · %s", users, trials, purchases, rub(balance))
	if balance > 0 {
		text += "\nЗа выплатой обратитесь в поддержку."
	}
	if rules.percent > 0 {
		text += fmt.Sprintf("\n\nЗа покупки друзей · %d%% от суммы в рублях", rules.percent)
	}
	if rules.days > 0 {
		text += fmt.Sprintf("\nЗа первую покупку друга · %d дн. подписки", rules.days)
	}
	return text, nil
}

func (s Service) referralMessage(ctx context.Context, n notice) (string, error) {
	var credit, balance int64
	var days int
	var granted, expires sql.NullTime
	err := s.DB.QueryRowContext(ctx, `WITH rewards AS (SELECT * FROM (`+referralLedger+`) l WHERE service=$1 AND recipient=$2)
 SELECT credit,days,granted,(SELECT sum(credit) FROM rewards)+(SELECT coalesce(sum(amount),0) FROM franchise_adjustments WHERE service=$1 AND chat=$2),
 (SELECT expires FROM franchise_access WHERE service=$1 AND chat=$2 AND slot='main')
 FROM rewards WHERE order_id=$3 AND paid>0`, n.service, n.chat, n.source).Scan(&credit, &days, &granted, &balance, &expires)
	if err != nil {
		return "", ignoreEmpty(err)
	}
	if n.kind == "credit" && credit > 0 {
		return n.live.noticeTemplate(n.kind).render(n.name, map[string]string{"бонус": rub(credit), "баланс": rub(balance)}), nil
	}
	if n.kind == "days" && days > 0 && granted.Valid && expires.Valid && expires.Time.After(time.Now()) {
		return n.live.noticeTemplate(n.kind).render(n.name, map[string]string{"дни": fmt.Sprintf("%d дн.", days), "дата": mskDate(expires.Time)}), nil
	}
	return "", nil
}

type dayTarget struct {
	ID            int64
	Before, Until time.Time
}

// Store absolute dates before contacting Remnawave. A timeout after a
// successful PATCH or a restart between slots must not add another period.
func (s Service) grantDays(ctx context.Context, tx *sql.Tx, o order, days int, raw []byte) error {
	r, err := s.remna(ctx, o.PID, o.Live.Connection)
	if err != nil {
		return err
	}
	snap, err := s.snapshot(ctx, r, o)
	if err != nil {
		return err
	}
	targets := map[string]dayTarget{}
	if raw == nil {
		now := time.Now().UTC()
		for slot, a := range snap.Keys {
			// A supplementary key from a different, expired plan stays retired.
			if slot == "wl" && !a.ExpireAt.After(now) && !a.ExpireAt.Equal(snap.Keys["main"].ExpireAt) {
				continue
			}
			if !usable(a) {
				return errInactive
			}
			start := a.ExpireAt
			if start.Before(now) {
				start = now
			}
			targets[slot] = dayTarget{a.ID, a.ExpireAt, start.UTC().AddDate(0, 0, days).Truncate(time.Millisecond)}
		}
		if targets["main"].ID == 0 {
			return errInactive
		}
		if strings.HasPrefix(o.ID, "opening-") {
			err = s.DB.QueryRowContext(ctx, `UPDATE franchise_opening SET targets=coalesce(targets,$2) WHERE id=$1 AND granted IS NULL RETURNING targets`, o.ID, Encode(targets)).Scan(&raw)
		} else {
			err = s.DB.QueryRowContext(ctx, `UPDATE franchise_referrals SET targets=coalesce(targets,$2)
  WHERE order_id=$1 AND granted IS NULL RETURNING targets`, o.ID, Encode(targets)).Scan(&raw)
		}
		if err != nil {
			return err
		}
	}
	if json.Unmarshal(raw, &targets) != nil || targets["main"].ID == 0 {
		return ErrConflict
	}
	// Refuse a stale pair before patching either key. A manual retry uses
	// exactly the same absolute targets as the interrupted worker.
	for slot, goal := range targets {
		a := snap.Keys[slot]
		if goal.ID <= 0 || a.ID != goal.ID || !usable(a) || !goal.Until.After(time.Now()) {
			return ErrConflict
		}
		// Only the saved expiry is evidence of this grant. A newer date
		// might be a separate renewal, including after a lost response.
		if !a.ExpireAt.Equal(goal.Until) && !a.ExpireAt.Equal(goal.Before) {
			return ErrConflict
		}
	}
	for _, slot := range []string{"main", "wl"} {
		goal, ok := targets[slot]
		if !ok {
			continue
		}
		a := snap.Keys[slot]
		if !a.ExpireAt.Equal(goal.Until) || a.Status == "EXPIRED" {
			change := obj{"id": goal.ID, "expireAt": goal.Until}
			// Extending time must not lift a traffic limit.
			if a.Status != "LIMITED" {
				change["status"] = "ACTIVE"
			}
			_ = r.call(ctx, "PATCH", "/users", change, nil)
			a, err = r.lookup(ctx, o.Service, o.Chat, slot, o.Live)
			if err != nil || a.ID != goal.ID || !a.ExpireAt.Equal(goal.Until) || (a.Status != "ACTIVE" && a.Status != "LIMITED") {
				return errRemote
			}
		}
		if _, err = tx.ExecContext(ctx, `UPDATE franchise_access SET expires=$5 WHERE service=$1 AND chat=$2 AND slot=$3 AND remote_id=$4`, o.Service, o.Chat, slot, a.ID, a.ExpireAt); err != nil {
			return err
		}
	}
	if strings.HasPrefix(o.ID, "opening-") {
		_, err = tx.ExecContext(ctx, `WITH done AS (UPDATE franchise_opening SET granted=now() WHERE id=$1 AND granted IS NULL RETURNING *)
 INSERT INTO franchise_notices(service,chat,kind,source) SELECT service,chat,'days',id FROM done ON CONFLICT DO NOTHING`, o.ID)
		return err
	}
	_, err = tx.ExecContext(ctx, `WITH done AS (UPDATE franchise_referrals SET granted=now() WHERE order_id=$1 AND granted IS NULL RETURNING *)
 INSERT INTO franchise_notices(service,chat,kind,source) SELECT service,recipient,'days',order_id FROM done ON CONFLICT DO NOTHING`, o.ID)
	return err
}

// Keep saved dates for manual reconciliation. Infinite retry marks a
// disputed grant without consuming it or blocking a later purchase.
// Only attempts with a durable target count against the retry limit.
const maxDayAttempts = 6

func deferDays(ctx context.Context, tx *sql.Tx, id string, conflict bool) error {
	table, key, recipient := "franchise_referrals", "order_id", "recipient"
	if strings.HasPrefix(id, "opening-") {
		table, key, recipient = "franchise_opening", "id", "chat"
	}
	const attempts = "coalesce((targets#>>'{main,Failures}')::int,0)+1"
	// A manual retry authorizes one attempt, not a new backoff cycle.
	_, err := tx.ExecContext(ctx, `UPDATE `+table+` r SET
 retry=CASE WHEN targets IS NOT NULL AND ($2 OR `+attempts+` >= $3 OR EXISTS (
 SELECT FROM franchise_day_reviews v WHERE v.service=r.service AND v.chat=r.`+recipient+` AND v.reward=$1 AND v.action='retryDays'
 )) THEN 'infinity'::timestamptz ELSE now()+interval '5 minutes' END,
 targets=jsonb_set(targets,'{main,Failures}',to_jsonb(`+attempts+`))
 WHERE `+key+`=$1 AND granted IS NULL`, id, conflict, maxDayAttempts)
	return err
}

func (s Service) nextReferral(ctx context.Context) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var o order
	var days int
	var live, targets []byte
	const eligibleFrom = `
 FROM (` + referralLedger + `) r JOIN franchise_clients c ON c.service=r.service AND c.chat=r.recipient
 JOIN franchise_services f ON f.id=c.service
 WHERE f.running AND f.deletion IS NULL AND r.days>0 AND r.granted IS NULL AND r.retry<=now() AND r.paid>0
 AND EXISTS(SELECT FROM franchise_access a WHERE a.service=c.service AND a.chat=c.chat AND a.slot='main')
 AND NOT c.banned AND (r.targets IS NOT NULL OR ((r.payer IS NULL OR coalesce((f.live#>>'{Notifications,ReferralDays}')::int,5)>0)
 AND NOT EXISTS(SELECT FROM franchise_orders p WHERE p.service=c.service AND p.chat=c.chat AND p.status='paid')))
 AND NOT EXISTS(SELECT FROM (` + referralLedger + `) b WHERE b.service=c.service AND b.recipient=c.chat AND b.paid>0
 AND b.granted IS NULL AND b.targets IS NOT NULL AND isfinite(b.retry) AND b.order_id<>r.order_id)`
	// A saved target must finish before the next payment can run. Check again
	// under the client lock in case an earlier worker has just committed.
	err = tx.QueryRowContext(ctx, `SELECT r.order_id `+eligibleFrom+` ORDER BY r.retry,r.order_id LIMIT 1 FOR NO KEY UPDATE OF c SKIP LOCKED FOR KEY SHARE OF f SKIP LOCKED`).Scan(&o.ID)
	if err == nil {
		err = tx.QueryRowContext(ctx, `SELECT r.service,r.recipient,f.project_id,f.live,r.days,r.targets `+eligibleFrom+` AND r.order_id=$1`, o.ID).Scan(&o.Service, &o.Chat, &o.PID, &live, &days, &targets)
	}
	if err != nil {
		return false, ignoreEmpty(err)
	}
	if json.Unmarshal(live, &o.Live) != nil {
		return false, ErrUnavailable
	}
	op, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	// Roll back partial local changes while retaining the customer lock
	// until the backoff or review decision commits.
	if _, err = tx.ExecContext(ctx, "SAVEPOINT grant_days"); err != nil {
		return true, err
	}
	if err = s.grantDays(op, tx, o, days, targets); err != nil {
		if _, undo := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT grant_days"); undo != nil {
			return true, errors.Join(err, undo)
		}
		if e := deferDays(ctx, tx, o.ID, errors.Is(err, ErrConflict)); e != nil {
			return true, errors.Join(err, e)
		}
		return true, errors.Join(err, tx.Commit())
	}
	return true, tx.Commit()
}

func (s Service) referralLoop(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		for range 8 {
			more, err := s.nextReferral(ctx)
			if err != nil {
				if ctx.Err() == nil {
					log.Print("franchises: referral grant deferred")
				}
				break
			}
			if !more {
				break
			}
		}
	}
}
