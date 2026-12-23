package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type order struct {
	FirstName                                  string
	Expires                                    sql.NullTime
	Purchase                                   *purchase
	ID, Service, PID, Status, Charge, Currency string
	Chat                                       int64
	Amount                                     int
	Target                                     sql.NullTime
	Plan                                       Plan
	Live                                       Config
}

func (s Service) verify(ctx context.Context, o order) error {
	token, e := s.token(ctx, o.Service)
	if e != nil {
		return e
	}
	type partner struct {
		User    person
		Payload string `json:"invoice_payload"`
	}
	type transfer struct {
		ID               string
		Amount           int
		Source, Receiver *partner
	}
	for offset := 0; offset < 1000; offset += 100 {
		var page struct{ Transactions []transfer }
		if callBot(ctx, token, "getStarTransactions", obj{"offset": offset, "limit": 100}, &page) != nil {
			break
		}
		for _, tr := range page.Transactions {
			p := tr.Source
			if o.Status == "refund_check" {
				p = tr.Receiver
			}
			if tr.ID == o.Charge && p != nil && p.User.ID == o.Chat && tr.Amount == o.Amount && p.Payload == o.ID {
				return nil
			}
		}
		if len(page.Transactions) < 100 {
			break
		}
	}
	return errors.New("Платёж не подтверждён журналом Telegram.")
}
func (s Service) fulfil(ctx context.Context, o order) error {
	r, e := s.remna(ctx, o.PID, o.Live.Connection)
	if e != nil {
		return e
	}
	catalog, e := r.catalog(ctx)
	if e != nil {
		return e
	}
	rule := o.Live
	rule.Trial = nil
	rule.Plans = []Plan{o.Plan}
	if e = rule.checkAccess(catalog); e != nil {
		return e
	}
	if o.Purchase != nil {
		return s.fulfilPurchase(ctx, o, r)
	}
	if !o.Target.Valid {
		v, e := r.lookup(ctx, o.Service, o.Chat, "main", o.Live)
		if e != nil && !errors.Is(e, errMissing) {
			return e
		}
		start := time.Now().UTC()
		if v.ExpireAt.After(start) {
			start = v.ExpireAt
		}
		end := start.AddDate(0, 0, o.Plan.Days).Truncate(time.Millisecond)
		// Commit before calling any mutable endpoint. Never recalculate after an ambiguous response.
		if e = s.DB.QueryRowContext(ctx, `UPDATE franchise_orders SET target=coalesce(target,$2) WHERE id=$1 AND status='paid' RETURNING target`, o.ID, end).Scan(&o.Target); e != nil {
			return ErrUnavailable
		}
	}
	for _, slot := range []string{"main", "wl"} {
		if slot == "wl" && len(o.Plan.Extra) == 0 {
			continue
		}
		v, e := r.ensure(ctx, o.Service, o.Chat, slot, o.Live, o.Plan, o.Target.Time)
		if e != nil {
			return e
		}
		if _, e = s.DB.ExecContext(ctx, `INSERT INTO franchise_access(service,chat,slot,remote_id,expires) VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(service,chat,slot) DO UPDATE SET remote_id=$4,expires=$5`, o.Service, o.Chat, slot, v.ID, o.Target.Time); e != nil {
			return ErrUnavailable
		}
	}
	return nil
}
func (s Service) advance(ctx context.Context, o order, tx *sql.Tx) error {
	switch o.Status {
	case "verify", "refund_check":
		if e := s.verify(ctx, o); e != nil {
			return e
		}
		if o.Status == "refund_check" {
			_, e := tx.ExecContext(ctx, `UPDATE franchise_orders SET status='refunded',detail='Возврат подтверждён. Сверьте выданный доступ.' WHERE id=$1`, o.ID)
			return e
		}
		_, e := tx.ExecContext(ctx, `UPDATE franchise_orders SET status='paid',paid=now(),attempt=0,detail='',retry=now() WHERE id=$1`, o.ID)
		return e
	case "paid":
		if e := s.fulfil(ctx, o); e != nil {
			return e
		}
		if o.Purchase != nil {
			if _, e := tx.ExecContext(ctx, `UPDATE franchise_clients SET extra_seats=(SELECT (allocation->>'Extra')::int FROM franchise_orders WHERE id=$1) WHERE service=$2 AND chat=$3`, o.ID, o.Service, o.Chat); e != nil {
				return e
			}
		}
		return finishDelivery(ctx, tx, o)
	case "delivered":
		msg, e := s.accountReply(ctx, o.PID, o.Service, o.Chat, o.Live)
		if e != nil {
			return e
		}
		if o.Amount > 0 {
			paymentConfirmation(&msg, o)
		}
		key, e := s.token(ctx, o.Service)
		if e != nil {
			return e
		}
		if s.send(ctx, o.Service, key, msg) != nil {
			return errors.New("Не удалось отправить ссылку.")
		}
		_, e = tx.ExecContext(ctx, `UPDATE franchise_orders SET notice=now(),detail='' WHERE id=$1`, o.ID)
		return e
	}
	return nil
}
func (s Service) next(ctx context.Context) (bool, error) {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return false, e
	}
	defer tx.Rollback()
	var o order
	var live, plan, terms []byte
	// Lock a single customer's work across workers. The absolute target is
	// persisted on a separate connection so it survives a crashed worker.
	e = tx.QueryRowContext(ctx, `SELECT o.id,o.service,o.chat,o.status,s.project_id,o.plan,s.live,o.amount,coalesce(o.charge,''),o.target,o.purchase,o.currency,
 f.first_name,coalesce((SELECT a.expires FROM franchise_access a WHERE a.service=o.service AND a.chat=o.chat AND a.slot='main'),o.target)
 FROM franchise_orders o JOIN franchise_services s ON s.id=o.service JOIN franchise_clients f ON f.service=o.service AND f.chat=o.chat
 WHERE s.running AND o.retry<=now() AND (o.status IN ('verify','paid','refund_check') OR (o.status='delivered' AND o.notice IS NULL AND o.attempt<10 AND coalesce(s.send_after,'-infinity')<=now()))
 AND NOT EXISTS(SELECT FROM franchise_orders older WHERE older.service=o.service AND older.chat=o.chat AND older.status='paid'
 AND (older.paid,older.id)<(o.paid,o.id) AND o.status='paid')
 ORDER BY o.retry LIMIT 1 FOR NO KEY UPDATE OF f SKIP LOCKED FOR KEY SHARE OF s SKIP LOCKED`).Scan(&o.ID, &o.Service, &o.Chat, &o.Status, &o.PID, &plan, &live, &o.Amount, &o.Charge, &o.Target, &terms, &o.Currency, &o.FirstName, &o.Expires)
	if e == sql.ErrNoRows {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if terms != nil && json.Unmarshal(terms, &o.Purchase) != nil {
		return false, ErrUnavailable
	}
	if json.Unmarshal(live, &o.Live) != nil || json.Unmarshal(plan, &o.Plan) != nil {
		return false, ErrUnavailable
	}
	op, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := s.advance(op, o, tx); err != nil {
		if o.Status == "delivered" && errors.Is(err, errRemote) {
			// A failed link lookup has not contacted Telegram. Keep its send
			// budget intact and back off by elapsed time since delivery. Stop
			// after three days, or sooner if the subscription has expired.
			_, e = tx.ExecContext(ctx, `UPDATE franchise_orders o SET
 attempt=CASE WHEN delivered>statement_timestamp()-interval '72 hours'
 AND (target IS NULL OR target>statement_timestamp())
 AND EXISTS (SELECT FROM franchise_access a WHERE a.service=o.service AND a.chat=o.chat AND a.expires>statement_timestamp())
 THEN attempt ELSE 10 END,
 retry=statement_timestamp()+least(interval '15 minutes',interval '10 seconds'+greatest(interval '0 seconds',statement_timestamp()-delivered)),
 detail='Подписка выдана. Не удалось проверить ссылку Remnawave.'
 WHERE id=$1 AND status='delivered' AND notice IS NULL`, o.ID)
			if e != nil {
				return false, e
			}
			return true, tx.Commit()
		}
		msg := "Ожидает повторной проверки Remnawave."
		for _, known := range []error{errQuota, errSeats, errInactive, ErrConflict} {
			if errors.Is(err, known) {
				msg = known.Error()
			}
		}
		if o.Status == "verify" || o.Status == "refund_check" {
			msg = "Ожидает сверки транзакции Telegram."
		}
		if o.Status == "delivered" {
			msg = "Подписка выдана, сообщение не доставлено."
		}
		_, e = tx.ExecContext(ctx, `UPDATE franchise_orders SET attempt=attempt+1,retry=statement_timestamp()+(least(900,10*power(2,least(attempt,7))) * interval '1 second'),detail=$2 WHERE id=$1 AND status=$3`, o.ID, msg, o.Status)
		if e != nil {
			return false, e
		}
	}
	return true, tx.Commit()
}
func (s Service) Run(ctx context.Context) {
	go s.noticeLoop(ctx)
	go s.reminderLoop(ctx)
	go s.deviceLoop(ctx)
	go s.referralLoop(ctx)
	go s.mailLoop(ctx)
	go s.partnerLoop(ctx)
	go s.billingLoop(ctx)
	go s.expiryLoop(ctx)
	go s.drain(ctx)
	go s.purgeLoop(ctx)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			for i := 0; i < 32; i++ {
				if more, e := s.next(ctx); e != nil || !more {
					break
				}
			}
		}
	}
}
