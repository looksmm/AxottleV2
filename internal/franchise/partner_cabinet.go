package franchise

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
)

type partnerPromo struct {
	Code    string
	Percent int
	Enabled bool
}

var telegramContact = regexp.MustCompile(`^@[a-zA-Z][a-zA-Z0-9_]{4,31}$`)

func (b Business) rate(p Plan) int {
	if p.PartnerRate != nil {
		return *p.PartnerRate
	}
	return b.Rate
}

func (b Business) partnerPromos() bool {
	return partnerID(b.Partner) > 0 && b.MaxDiscount > 0
}

// Creation uses the base rate. At checkout each plan can override it.
func (b Business) promoLimit() int {
	if !b.partnerPromos() {
		return 0
	}
	return min(b.MaxDiscount, b.Rate/100)
}

// Discounts for a franchise must never consume the platform's part of a plan.
// A shop without a beneficiary can still run its own campaigns.
func (b Business) allowsDiscount(p Plan, percent int) bool {
	return percent > 0 && percent <= b.MaxDiscount && (b.Partner == "" || percent*100 <= b.rate(p))
}

func (o owner) isPartner() bool {
	return !o.Guest && o.Chat > 0 && o.Session != "" && o.Chat == partnerID(o.Live.Business.Partner)
}

// Read the session, publication and ledger in one snapshot. Only mutations
// need to serialize with checkout on the service and session rows.
func (s Service) partnerCabinet(ctx context.Context, o owner, q accountRequest) (any, error) {
	if !o.isPartner() {
		return nil, ErrAccess
	}
	readOnly := q.Action == "partner"
	var opts *sql.TxOptions
	if readOnly {
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	tx, e := s.DB.BeginTx(ctx, opts)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer tx.Rollback()
	b := o.Live.Business
	if readOnly {
		var ok int
		err := tx.QueryRowContext(ctx, registeredOwner, o.Service, o.Epoch, o.Session, o.Chat).Scan(&ok)
		if err == sql.ErrNoRows {
			return nil, ErrAccess
		}
		if err != nil {
			return nil, ErrUnavailable
		}
	} else {
		if !lockOwner(ctx, tx, o) {
			return nil, ErrAccess
		}
		if err := changePartner(ctx, tx, o.Service, o.Chat, b, q); err != nil {
			return nil, err
		}
		// Invalidate outstanding Telegram confirmations after a browser change.
		if _, e = tx.ExecContext(ctx, "DELETE FROM franchise_partner_dialogs WHERE service=$1 AND chat=$2", o.Service, o.Chat); e != nil {
			return nil, ErrUnavailable
		}
	}
	list, e := balances(ctx, tx, o.Service, o.Chat)
	if e != nil {
		return nil, e
	}
	payouts, e := listPayouts(ctx, tx, o.Service, o.Chat)
	if e != nil {
		return nil, e
	}
	rows, e := tx.QueryContext(ctx, "SELECT code,percent,enabled FROM franchise_promos WHERE service=$1 AND beneficiary=$2 ORDER BY created_at DESC", o.Service, o.Chat)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer rows.Close()
	var promos []partnerPromo
	for rows.Next() {
		var p partnerPromo
		if rows.Scan(&p.Code, &p.Percent, &p.Enabled) != nil {
			return nil, ErrUnavailable
		}
		promos = append(promos, p)
	}
	if rows.Err() != nil || tx.Commit() != nil {
		return nil, ErrUnavailable
	}
	return obj{"Balances": list, "Payouts": payouts, "Promos": promos, "Rate": b.Rate, "Hold": b.Hold, "MaxDiscount": b.promoLimit(), "PromoUses": b.PromoUses}, nil
}

func listPayouts(ctx context.Context, tx *sql.Tx, id string, who int64) ([]Payout, error) {
	return recentPayouts(ctx, tx, id, who, 100)
}

func recentPayouts(ctx context.Context, tx *sql.Tx, id string, who int64, limit int) ([]Payout, error) {
	rows, e := tx.QueryContext(ctx, `SELECT id,beneficiary::text,currency,reference,state,amount,created_at,contact FROM franchise_payouts
 WHERE service=$1 AND ($2::bigint=0 OR beneficiary=$2) ORDER BY (state='reserved') DESC, created_at DESC, id LIMIT $3`, id, who, limit)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer rows.Close()
	var list []Payout
	for rows.Next() {
		var p Payout
		if rows.Scan(&p.ID, &p.Beneficiary, &p.Currency, &p.Reference, &p.State, &p.Amount, &p.Created, &p.Contact) != nil {
			return nil, ErrUnavailable
		}
		list = append(list, p)
	}
	if rows.Err() != nil {
		return nil, ErrUnavailable
	}
	return list, nil
}

// Both callers hold the service row lock and verify their respective identity
// and publication before changing codes or reserving funds.
func changePartner(ctx context.Context, tx *sql.Tx, service string, chat int64, b Business, q accountRequest) error {
	if chat <= 0 || chat != partnerID(b.Partner) {
		return ErrAccess
	}
	var e error
	switch q.Action {
	case "partner":
	case "promoAdd", "promoRemove", "promoEdit", "promoPause", "promoResume":
		code := strings.ToUpper(strings.TrimSpace(q.Code))
		if len(code) > 32 || !idRE.MatchString(code) {
			return errors.New("Укажите до 32 латинских букв, цифр, дефисов или подчёркиваний.")
		}
		if q.Action != "promoRemove" && q.Action != "promoPause" && (q.Percent < 1 || q.Percent > b.promoLimit() || strings.EqualFold(b.Promo, code)) {
			return errLimit
		}
		var r sql.Result
		switch q.Action {
		case "promoRemove":
			r, e = tx.ExecContext(ctx, "DELETE FROM franchise_promos WHERE service=$1 AND beneficiary=$2 AND code=$3", service, chat, code)
		case "promoEdit":
			r, e = tx.ExecContext(ctx, "UPDATE franchise_promos SET percent=$4 WHERE service=$1 AND beneficiary=$2 AND code=$3", service, chat, code, q.Percent)
		case "promoPause", "promoResume":
			r, e = tx.ExecContext(ctx, "UPDATE franchise_promos SET enabled=$4 WHERE service=$1 AND beneficiary=$2 AND code=$3 AND enabled<>$4 AND percent=$5", service, chat, code, q.Action == "promoResume", q.Percent)
		case "promoAdd":
			r, e = tx.ExecContext(ctx, `INSERT INTO franchise_promos(service,beneficiary,code,percent)
    SELECT $1,$2,$3,$4 WHERE (SELECT count(*) FROM franchise_promos WHERE service=$1 AND beneficiary=$2)<100
    ON CONFLICT DO NOTHING`, service, chat, code, q.Percent)
			if e == nil {
				if n, _ := r.RowsAffected(); n != 1 {
					return errors.New("Такой промокод уже есть или достигнут лимит в 100 кодов.")
				}
			}
		}
		if e == nil {
			if n, _ := r.RowsAffected(); n != 1 {
				return ErrConflict
			}
		}
	case "withdraw":
		contact := strings.TrimSpace(q.Contact)
		if !telegramContact.MatchString(contact) || (q.Currency != "RUB" && q.Currency != "XTR") || len(q.Request) != 32 || !idRE.MatchString(q.Request) {
			return errors.New("Укажите валюту и контакт Telegram в формате @username.")
		}
		list, err := balances(ctx, tx, service, chat)
		if err != nil {
			return err
		}
		var amount int64
		for _, v := range list {
			if v.Currency == q.Currency {
				amount = v.Available
			}
		}
		if amount <= 0 || amount != q.Amount {
			return ErrConflict
		}
		r, err := tx.ExecContext(ctx, `INSERT INTO franchise_payouts(id,service,beneficiary,currency,reference,amount,actor,state,contact)
   SELECT $1,$2,$3,$4,$5,$6,$7,'reserved',$8 WHERE NOT EXISTS(
   SELECT FROM franchise_payouts WHERE service=$2 AND beneficiary=$3 AND currency=$4 AND state='reserved')
   ON CONFLICT DO NOTHING`, uid(), service, chat, q.Currency, "tg-"+q.Request, amount, "telegram:"+b.Partner, contact)
		if err != nil {
			return ErrUnavailable
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return ErrConflict
		}
	default:
		return ErrAccess
	}
	if e != nil {
		return ErrUnavailable
	}
	return nil
}
