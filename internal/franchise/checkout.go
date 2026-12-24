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

var errSession = errors.New("Ссылка недействительна или устарела. Запросите новую ссылку на оплату.")
var errLimit = errors.New("Промокод недействителен, достигнут лимит или цена ниже допустимой.")

type storeInput struct {
	Code, Plan, Provider, Promo string
	Amount                      int64
}
type checkout struct {
	Order, URL, Status string
	Amount             int64
}

func planID(p Plan) string { return hash(string(Encode(p)))[:16] }
func (s Service) merchant(ctx context.Context, id, provider string) (merchant, error) {
	var m merchant
	if !providerName(provider) || s.Vault == nil {
		return m, ErrAccess
	}
	var digest string
	if s.DB.QueryRowContext(ctx, "SELECT shop,token_digest FROM franchise_merchants WHERE service=$1 AND provider=$2", id, provider).Scan(&m.shop, &digest) != nil {
		return m, ErrUnavailable
	}
	raw, _, e := s.Vault.Get(ctx, merchantKey(id, provider))
	if e != nil || hash(string(raw)) != digest {
		return m, ErrUnavailable
	}
	m.provider = provider
	m.token = string(raw)
	return m, nil
}

// The partner's preview and checkout use the same published prices,
// integer rounding and monthly reservations. Personal offers do not use
// a promo activation, but do count towards the shared budget.
func (b Business) discountFor(p Plan, percent int, spent int64) (int64, string) {
	if !b.allowsDiscount(p, percent) {
		if percent > b.MaxDiscount {
			return 0, "превышен потолок скидки"
		}
		return 0, "скидка больше доли по тарифу"
	}
	discount := p.Kopecks * int64(percent) / 100
	switch {
	case discount <= 0:
		return 0, "скидка меньше копейки"
	case p.Kopecks-discount < b.Floor:
		return 0, "цена ниже минимума"
	case b.Budget > 0 && discount > b.Budget-spent:
		return 0, "недостаточно бюджета на месяц"
	}
	return discount, ""
}

func (b Business) promoDiscount(p Plan, percent int, uses, spent int64) (int64, string) {
	if b.PromoUses > 0 && uses >= int64(b.PromoUses) {
		return 0, "исчерпан лимит активаций за месяц"
	}
	return b.discountFor(p, percent, spent)
}

// Discounts never stack. A tie consumes only the personal benefit. The
// invoice reservation and the budget query share the service row lock.
func quote(ctx context.Context, tx *sql.Tx, id string, chat int64, v Business, p Plan, code string) (int64, bool, error) {
	if v.valid() != nil {
		return 0, false, errLimit
	}
	if code != "" {
		if len(code) > 32 || !idRE.MatchString(code) {
			return 0, false, errLimit
		}
		if !strings.EqualFold(v.Promo, code) {
			if !v.partnerPromos() {
				return 0, false, errLimit
			}
			err := tx.QueryRowContext(ctx, "SELECT percent FROM franchise_promos WHERE service=$1 AND beneficiary=$2 AND code=$3 AND enabled", id, partnerID(v.Partner), strings.ToUpper(code)).Scan(&v.PromoPercent)
			if err == sql.ErrNoRows {
				return 0, false, errLimit
			}
			if err != nil {
				return 0, false, ErrUnavailable
			}
		}
		if !v.allowsDiscount(p, v.PromoPercent) {
			return 0, false, errLimit
		}
	}
	today := time.Now().In(time.FixedZone("MSK", 3*3600)).Format(time.DateOnly)
	personal := 0
	for _, d := range v.Personal {
		if partnerID(d.Chat) == chat && d.Until >= today && v.allowsDiscount(p, d.Percent) {
			personal = d.Percent
			break
		}
	}
	promo := code != "" && v.PromoPercent > personal
	if personal == 0 && !promo {
		return p.Kopecks, false, nil
	}
	// A zero monthly cap is unlimited. MaxDiscount alone enables discounts.
	var uses, spent int64
	if v.Budget > 0 || v.PromoUses > 0 {
		var err error
		uses, spent, err = discountUsage(ctx, tx, id)
		if err != nil {
			return 0, false, err
		}
	}
	if promo {
		if discount, _ := v.promoDiscount(p, v.PromoPercent, uses, spent); discount > 0 {
			return p.Kopecks - discount, true, nil
		}
	}
	if personal > 0 {
		if discount, _ := v.discountFor(p, personal, spent); discount > 0 {
			return p.Kopecks - discount, false, nil
		}
	}
	if code != "" {
		return 0, false, errLimit
	}
	return p.Kopecks, false, nil
}

// The client can name a plan but cannot supply a recipient, subscription
// parameters, or a price. The echoed amount is a guard against price changes.
func (s Service) checkout(ctx context.Context, domain, squad string, in storeInput, create bool) (checkout, error) {
	var result checkout
	digest, err := s.paymentDigest(domain, in.Code)
	if !providerName(in.Provider) || err != nil {
		return result, errSession
	}
	const source = ` FROM franchise_services s JOIN franchise_store_sessions t ON t.service=s.id AND s.published=t.epoch
 JOIN franchise_claims h ON h.service=s.id AND h.resource='host:'||$1
 JOIN franchise_clients c ON c.service=s.id AND c.chat=t.chat AND NOT c.banned
 WHERE s.running AND s.deletion IS NULL AND s.live->>'Domain'=$1 AND s.live->>'External'=$2 AND t.digest=$3 AND t.expires>now()`
	var id string
	var chat int64
	if s.DB.QueryRowContext(ctx, "SELECT s.id,t.chat"+source, domain, squad, digest).Scan(&id, &chat) != nil {
		return result, errSession
	}
	v, e := s.webMembership(ctx, id, chat, false)
	if e != nil {
		return result, e
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return result, ErrUnavailable
	}
	defer tx.Rollback()
	var raw []byte
	var fixedPlan string
	e = tx.QueryRowContext(ctx, "SELECT s.live,t.plan_id"+source+" AND s.id=$4 AND t.chat=$5 FOR UPDATE OF s,t", domain, squad, digest, id, chat).Scan(&raw, &fixedPlan)
	if e != nil || fixedPlan != "" && fixedPlan != in.Plan || !v.current(ctx, tx, id, chat) {
		return result, errSession
	}
	c, e := liveConfig(raw)
	if e != nil {
		return result, ErrUnavailable
	}
	var prior []byte
	var provider string
	e = tx.QueryRowContext(ctx, `SELECT id,CASE WHEN NOT cancel_requested THEN coalesce(invoice_url,'') ELSE '' END,status,amount,plan,provider FROM franchise_orders WHERE service=$1 AND chat=$2 AND client_request=$3`, id, chat, digest).Scan(&result.Order, &result.URL, &result.Status, &result.Amount, &prior, &provider)
	if e == nil {
		var existing Plan
		if json.Unmarshal(prior, &existing) != nil || planID(existing) != in.Plan || provider != in.Provider || create && in.Amount != result.Amount {
			return checkout{}, ErrConflict
		}
		if result.Status != "invoiced" {
			result.URL = ""
		}
		return result, nil
	}
	if e != sql.ErrNoRows {
		return result, ErrUnavailable
	}
	var p Plan
	for _, option := range c.Plans {
		if option.Kopecks > 0 && planID(option) == in.Plan {
			p = option
			break
		}
	}
	if p.Kopecks == 0 {
		return result, ErrConflict
	}
	return s.issueInvoice(ctx, tx, id, chat, c, p, in, digest, nil, create)
}
func (s Service) issueInvoice(ctx context.Context, tx *sql.Tx, id string, chat int64, c Config, p Plan, in storeInput, digest string, pick *purchase, create bool) (checkout, error) {
	var result checkout
	var e error
	var allowed bool
	if tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM franchise_merchants WHERE service=$1 AND provider=$2 AND enabled)`, id, in.Provider).Scan(&allowed) != nil || !allowed {
		return result, ErrConflict
	}
	rules := c.Business
	if pick != nil && pick.Kind != renew && !c.Cabinet.DiscountExtras {
		if in.Promo != "" {
			return result, errLimit
		}
		rules.Personal = nil
	}
	var promo bool
	base := p
	if pick != nil && pick.Kind == renew && !c.Cabinet.DiscountExtras {
		base.Kopecks -= int64(pick.Seats) * c.Cabinet.SeatPrice
	}
	result.Amount, promo, e = quote(ctx, tx, id, chat, rules, base, strings.TrimSpace(in.Promo))
	result.Amount += p.Kopecks - base.Kopecks
	if e != nil {
		return result, e
	}
	result.Status = "quote"
	if !create {
		return result, nil
	}
	if result.Amount <= 0 || result.Amount != in.Amount {
		return checkout{}, ErrConflict
	}
	var pending int
	if tx.QueryRowContext(ctx, `SELECT count(*) FROM franchise_orders WHERE service=$1 AND chat=$2 AND provider IS NOT NULL AND status IN ('creating','review','invoiced')`, id, chat).Scan(&pending) != nil {
		return checkout{}, ErrUnavailable
	}
	if pending >= 3 {
		return checkout{}, errors.New("Уже есть три открытых счёта. Завершите оплату или обратитесь в поддержку.")
	}
	var terms []byte
	if pick != nil {
		terms = Encode(pick)
	}
	result.Order = uid()
	if _, e = tx.ExecContext(ctx, `INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,provider,client_request,retry,purchase) VALUES($1,$2,$3,$4,$5,'RUB','creating',$6,$7,now()+interval '2 minutes',$8)`, result.Order, id, chat, Encode(p), result.Amount, in.Provider, digest, terms); e != nil {
		return checkout{}, ErrUnavailable
	}
	var code string
	if promo {
		code = strings.ToUpper(strings.TrimSpace(in.Promo))
	}
	if recordTerms(ctx, tx, id, result.Order, c.Business, p, p.Kopecks, p.Kopecks-result.Amount, code) != nil || tx.Commit() != nil {
		return checkout{}, ErrUnavailable
	}
	// Do not retry POST on an ambiguous provider timeout. Keep the claim for reconciliation.
	op, cancel := context.WithTimeout(context.WithoutCancel(ctx), 18*time.Second)
	defer cancel()
	m, e := s.merchant(op, id, in.Provider)
	var inv invoice
	if e != nil {
		e = errDeclined
	} else {
		inv, e = m.create(op, bill{ID: result.Order, Amount: result.Amount})
	}
	if errors.Is(e, errDeclined) {
		_, _ = s.DB.ExecContext(op, `UPDATE franchise_orders SET status='failed',detail='Создание счёта отклонено. Проверьте доступ к кассе.' WHERE id=$1 AND status='creating'`, result.Order)
		return checkout{}, errDeclined
	}
	if e != nil {
		_, _ = s.DB.ExecContext(op, `UPDATE franchise_orders SET status='review',detail='Создание не подтверждено. Сверьте номер заказа в кассе.' WHERE id=$1 AND status='creating'`, result.Order)
		return checkout{}, errProvider
	}
	if e = s.DB.QueryRowContext(op, `UPDATE franchise_orders SET status='invoiced',external_id=$2,invoice_url=$3,expires_at=CASE WHEN provider IN ('cryptobot','cardlink') THEN created_at+interval '30 minutes' END,retry=now()+interval '10 seconds' WHERE id=$1 AND status='creating' RETURNING status`, result.Order, inv.ID, inv.URL).Scan(&result.Status); e != nil {
		return checkout{}, ErrUnavailable
	}
	result.URL = inv.URL
	return result, nil
}

// Only the worker contacts the provider. A browser can bring a check
// forward, but cannot steal its lease or set the state of a payment.
func (s Service) requestPaymentCheck(ctx context.Context, o owner) error {
	_, e := s.DB.ExecContext(ctx, `UPDATE franchise_orders SET retry=now()
    WHERE service=$1 AND chat=$2 AND status='invoiced' AND retry>now()
    AND (NOT $3 OR client_request=$4)
    AND checked_at<now()-interval '15 seconds'
    AND coalesce(poll_until,'-infinity')<=now()`, o.Service, o.Chat, o.Gift != "", o.digestOf(o.Request))
	if e != nil {
		return ErrUnavailable
	}
	return nil
}

// Claim briefly, release the transaction before network I/O. pollAmount only
// authorizes the existing immutable order, never a user-provided destination.
func (s Service) pollAmount(ctx context.Context) (bool, error) {
	var b bill
	var id, provider string
	var attempt int
	var cancel, closed, final, expired bool
	e := s.DB.QueryRowContext(ctx, `UPDATE franchise_orders o SET retry=now()+interval '50 seconds',poll_until=now()+interval '50 seconds',attempt=attempt+1 WHERE id=(
 SELECT id FROM franchise_orders WHERE status IN ('invoiced','closed') AND retry<=now()
 ORDER BY retry LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING service,provider,id,amount,external_id,attempt,cancel_requested,status='closed',coalesce(closed_at<=now()-interval '72 hours',false),
 coalesce(expires_at<=now(),false)`).Scan(&id, &provider, &b.ID, &b.Amount, &b.External, &attempt, &cancel, &closed, &final, &expired)
	if e == sql.ErrNoRows {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	m, e := s.merchant(ctx, id, provider)
	state := ""
	if e == nil {
		state, e = m.invoiceState(ctx, b)
	}
	declined := state == "declined" && e == nil && !closed && !cancel
	if state == "declined" {
		state = "failed"
	}
	detail := ""
	canCloseLocally := provider == "cardlink" || provider == "rollypay"
	// Only the initial status read can prove natural expiry. A requested
	// cancellation may cross the TTL while waiting for the worker. A toggle
	// (even an acknowledged one) still needs late settlement checks.
	expiredInactive := e == nil && provider == "cardlink" && expired && state == "closed"
	if cancel && e == nil && (state == "pending" || state == "processing" && canCloseLocally) {
		state, e = m.cancelPending(ctx, b)
	}
	switch {
	case e == nil && state == "paid":
		// Confirmed money always wins, including late settlement.
	case closed:
		stateBeforeClose := state
		state = "closed"
		detail = "Счёт закрыт в кабинете. Проверяем позднее зачисление."
		if final {
			if e == nil && (stateBeforeClose == "failed" || stateBeforeClose == "closed") {
				state = "cancelled"
				detail = ""
			} else {
				state = "review"
				detail = "Проверьте закрытый счёт в кассе."
			}
		}
	case expiredInactive:
		state = "cancelled"
		detail = "Срок действия счёта истёк."
	case e == nil && state == "closed":
		detail = "Счёт закрыт в кабинете. Проверяем позднее зачисление."
	case e == nil && (state == "failed" || state == "cancelled"):
	default:
		state = "invoiced"
		if e != nil {
			detail = "Повторяем сверку с кассой."
		}
		if attempt > 180 {
			state = "review"
			detail = "Проверьте счёт в кассе и возобновите сверку."
		}
	}
	charge := ""
	if state == "paid" {
		charge = fmt.Sprintf("%s:%s", provider, b.External)
	}
	_, e = s.DB.ExecContext(ctx, `WITH changed AS (UPDATE franchise_orders SET
 status=CASE WHEN cancel_requested AND $2='failed' THEN 'cancelled' ELSE $2 END,detail=$3,checked_at=now(),poll_until=NULL,
 closed_at=CASE WHEN $2='closed' THEN coalesce(closed_at,now()) ELSE closed_at END,
 cancel_requested=cancel_requested AND NOT $7 AND $2='invoiced',
 charge=nullif($4,''),paid=CASE WHEN $2='paid' THEN now() END,attempt=CASE WHEN $2='invoiced' THEN attempt ELSE 0 END,
 retry=CASE WHEN $2='closed' THEN now()+CASE WHEN closed_at>now()-interval '30 minutes' OR closed_at IS NULL THEN interval '60 seconds' ELSE interval '30 minutes' END
 WHEN cancel_requested AND NOT $7 THEN now() WHEN $2='invoiced' THEN now()+least(120,10+attempt*3)*interval '1 second' ELSE now() END,
 invoice_url=CASE WHEN $2='invoiced' THEN invoice_url END
 WHERE id=$1 AND status IN ('invoiced','closed') AND paid IS NULL AND attempt=$5 AND external_id=$6
 RETURNING service,chat,id,status)
 INSERT INTO franchise_notices(service,chat,kind,source)
 SELECT service,chat,'declined',id FROM changed WHERE $8 AND status='failed' ON CONFLICT DO NOTHING`, b.ID, state, detail, charge, attempt, b.External, cancel, declined)
	return true, e
}

// Each statement takes at most one batch and skips links currently being
// renewed. Only credentials expire. Orders and access records are independent.
func (s Service) expireLinks(ctx context.Context) error {
	var failures []error
	for _, table := range []string{"franchise_store_sessions", "franchise_gifts"} {
		_, err := s.DB.ExecContext(ctx, `DELETE FROM `+table+` WHERE ctid IN (
 SELECT ctid FROM `+table+` WHERE expires<=now() ORDER BY expires LIMIT 1024 FOR UPDATE SKIP LOCKED)`)
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// Keep cleanup independent of cashier latency and the invoice polling queue.
func (s Service) expiryLoop(ctx context.Context) {
	links := time.NewTicker(time.Minute)
	defer links.Stop()
	cleanup := time.NewTicker(15 * time.Minute)
	defer cleanup.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-links.C:
			batch, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := s.expireLinks(batch)
			cancel()
			if err != nil && ctx.Err() == nil {
				log.Print("franchises: expired link cleanup incomplete")
			}
		case <-cleanup.C:
			_, _ = s.DB.ExecContext(ctx, `DELETE FROM franchise_notices WHERE source<>'timer' AND created<now()-interval '30 days'`)
			_, _ = s.DB.ExecContext(ctx, `DELETE FROM franchise_key_confirmations WHERE expires<now()`)
			_, _ = s.DB.ExecContext(ctx, `DELETE FROM franchise_login WHERE expires<now()`)
			_, _ = s.DB.ExecContext(ctx, `DELETE FROM franchise_partner_dialogs WHERE expires<now()`)
			_, _ = s.DB.ExecContext(ctx, `DELETE FROM franchise_sessions WHERE issued<now()-interval '30 days' OR touched<now()-interval '7 days'`)
		}
	}
}

func (s Service) billingLoop(ctx context.Context) {
	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = s.DB.ExecContext(ctx, `UPDATE franchise_orders SET status='review',detail='Сверьте заказ в кассе.' WHERE status='creating' AND retry<now()`)
		case <-s.Billing:
		}
		for i := 0; i < 12; i++ {
			if more, e := s.pollAmount(ctx); !more || e != nil {
				break
			}
		}
	}
}

func discountUsage(ctx context.Context, tx *sql.Tx, id string) (int64, int64, error) {
	var uses, spent int64
	if tx.QueryRowContext(ctx, `SELECT count(*) FILTER(WHERE x.used_promo),coalesce(sum(x.discount),0) FROM franchise_splits x
 JOIN franchise_orders o ON o.id=x.order_id WHERE x.service=$1 AND x.discount>0 AND o.status NOT IN ('failed','refunded','cancelled','closed')
 AND x.created_at >= date_trunc('month',now(),'Europe/Moscow')`, id).Scan(&uses, &spent) != nil {
		return 0, 0, ErrUnavailable
	}
	return uses, spent, nil
}
