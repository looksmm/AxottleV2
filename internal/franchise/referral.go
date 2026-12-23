package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"
)

// The payer is locked by next. Delivery, the credit and its notification
// commit together. Historical purchases count for first-purchase eligibility.
func finishDelivery(ctx context.Context, tx *sql.Tx, o order) error {
	rules := o.Live.notifications()
	_, err := tx.ExecContext(ctx, `WITH done AS (
 UPDATE franchise_orders SET status='delivered',delivered=now(),attempt=0,detail='',retry=now()
 WHERE id=$1 AND status='paid' RETURNING id,service,chat,amount,currency
 ), added AS (
 INSERT INTO franchise_referrals(order_id,service,payer,recipient,percent,days)
 SELECT o.id,c.service,c.chat,c.ref,$2,CASE WHEN NOT EXISTS(
  SELECT FROM franchise_orders p WHERE p.service=c.service AND p.chat=c.chat AND p.id<>o.id
  AND p.delivered IS NOT NULL AND p.amount>0) THEN $3::integer ELSE 0 END
 FROM done o JOIN franchise_clients c USING(service,chat)
 JOIN franchise_clients parent ON parent.service=c.service AND parent.chat=c.ref AND parent.chat<>c.chat
 WHERE o.amount>0 AND o.currency='RUB' AND ($2::integer>0 OR $3::integer>0)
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
 WHERE o.status='delivered'`

func referralSummary(ctx context.Context, tx *sql.Tx, id string, chat int64, c Config) (string, error) {
	var users, trials, purchases, balance int64
	err := tx.QueryRowContext(ctx, `SELECT count(*),
 count(*) FILTER(WHERE EXISTS(SELECT FROM franchise_orders o WHERE o.service=c.service AND o.chat=c.chat AND o.status='delivered' AND o.currency='TRIAL')),
 coalesce(sum((SELECT count(*) FROM franchise_orders o WHERE o.service=c.service AND o.chat=c.chat AND o.status='delivered' AND o.amount>0
 AND coalesce(o.purchase->>'Kind','subscription')='subscription')),0),
 (SELECT coalesce(sum(credit),0) FROM (`+referralLedger+`) l WHERE service=$1 AND recipient=$2)
 FROM franchise_clients c WHERE c.service=$1 AND c.ref=$2`, id, chat).Scan(&users, &trials, &purchases, &balance)
	if err != nil {
		return "", err
	}
	text := fmt.Sprintf("Приглашено · %d\nАктивировали пробный период · %d\nПокупок подписки · %d\nРеферальный баланс · %s", users, trials, purchases, rub(balance))
	rules := c.notifications()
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
 SELECT credit,days,granted,(SELECT sum(credit) FROM rewards),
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
		err = s.DB.QueryRowContext(ctx, `UPDATE franchise_referrals SET targets=coalesce(targets,$2)
  WHERE order_id=$1 AND granted IS NULL RETURNING targets`, o.ID, Encode(targets)).Scan(&raw)
		if err != nil {
			return err
		}
	}
	if json.Unmarshal(raw, &targets) != nil || targets["main"].ID == 0 {
		return ErrUnavailable
	}
	for _, slot := range []string{"main", "wl"} {
		goal, ok := targets[slot]
		if !ok {
			continue
		}
		a := snap.Keys[slot]
		if a.ID != goal.ID || !usable(a) {
			return ErrConflict
		}
		if a.ExpireAt.Before(goal.Until) {
			if !a.ExpireAt.Equal(goal.Before) {
				return ErrConflict
			}
			_ = r.call(ctx, "PATCH", "/users", obj{"id": goal.ID, "expireAt": goal.Until}, nil)
			a, err = r.lookup(ctx, o.Service, o.Chat, slot, o.Live)
			if err != nil || a.ID != goal.ID || !usable(a) || !a.ExpireAt.Equal(goal.Until) {
				return errRemote
			}
		}
		if _, err = tx.ExecContext(ctx, `UPDATE franchise_access SET expires=$5 WHERE service=$1 AND chat=$2 AND slot=$3 AND remote_id=$4`, o.Service, o.Chat, slot, a.ID, a.ExpireAt); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `WITH done AS (UPDATE franchise_referrals SET granted=now() WHERE order_id=$1 AND granted IS NULL RETURNING *)
 INSERT INTO franchise_notices(service,chat,kind,source) SELECT service,recipient,'days',order_id FROM done ON CONFLICT DO NOTHING`, o.ID)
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
	err = tx.QueryRowContext(ctx, `SELECT r.order_id,r.service,r.recipient,f.project_id,f.live,r.days,r.targets
 FROM (`+referralLedger+`) r JOIN franchise_clients c ON c.service=r.service AND c.chat=r.recipient
 JOIN franchise_services f ON f.id=c.service
 WHERE f.running AND f.deletion IS NULL AND r.days>0 AND r.granted IS NULL AND r.retry<=now()
 AND coalesce((f.live#>>'{Notifications,ReferralDays}')::int,5)>0
 AND r.paid>0
 AND EXISTS(SELECT FROM franchise_access a WHERE a.service=c.service AND a.chat=c.chat AND a.slot='main')
 AND NOT EXISTS(SELECT FROM franchise_orders p WHERE p.service=c.service AND p.chat=c.chat AND p.status='paid')
 AND NOT EXISTS(SELECT FROM (`+referralLedger+`) b WHERE b.service=c.service AND b.recipient=c.chat AND b.paid>0
 AND b.granted IS NULL AND b.targets IS NOT NULL AND b.order_id<>r.order_id)
 ORDER BY r.retry,r.order_id LIMIT 1 FOR NO KEY UPDATE OF c SKIP LOCKED FOR KEY SHARE OF f SKIP LOCKED`).Scan(&o.ID, &o.Service, &o.Chat, &o.PID, &live, &days, &targets)
	if err != nil {
		return false, ignoreEmpty(err)
	}
	if json.Unmarshal(live, &o.Live) != nil {
		return false, ErrUnavailable
	}
	op, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	if err = s.grantDays(op, tx, o, days, targets); err != nil {
		tx.Rollback()
		_, delayErr := s.DB.ExecContext(ctx, `UPDATE franchise_referrals SET retry=now()+interval '5 minutes' WHERE order_id=$1 AND granted IS NULL`, o.ID)
		return true, errors.Join(err, delayErr)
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
