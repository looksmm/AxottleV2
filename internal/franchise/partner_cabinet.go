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
}

var telegramContact = regexp.MustCompile(`^@[a-zA-Z][a-zA-Z0-9_]{4,31}$`)

func (b Business) rate(p Plan) int {
	if p.PartnerRate != nil {
		return *p.PartnerRate
	}
	return b.Rate
}

func (b Business) partnerPromos() bool {
	return partnerID(b.Partner) > 0 && b.MaxDiscount > 0 && b.Budget > 0 && b.PromoUses > 0
}

// Discounts for a franchise must never consume the platform's part of a plan.
// A shop without a beneficiary can still run its own campaigns.
func (b Business) allowsDiscount(p Plan, percent int) bool {
	return percent > 0 && percent <= b.MaxDiscount && (b.Partner == "" || percent*100 <= b.rate(p))
}

func (o owner) isPartner() bool {
	return !o.Guest && o.Chat > 0 && o.Session != "" && o.Chat == partnerID(o.Live.Business.Partner)
}

// The session, published version and service lock are shared with checkout.
// The browser never supplies a service, partner ID, rate, hold or budget.
func (s Service) partnerCabinet(ctx context.Context, o owner, q accountRequest) (any, error) {
	if !o.isPartner() {
		return nil, ErrAccess
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer tx.Rollback()
	if !lockOwner(ctx, tx, o) {
		return nil, ErrAccess
	}
	b := o.Live.Business
	switch q.Action {
	case "partner":
	case "promoAdd", "promoRemove":
		code := strings.ToUpper(strings.TrimSpace(q.Code))
		if len(code) > 32 || !idRE.MatchString(code) {
			return nil, errors.New("Укажите до 32 латинских букв, цифр, дефисов или подчёркиваний.")
		}
		if q.Action == "promoRemove" {
			_, e = tx.ExecContext(ctx, "DELETE FROM franchise_promos WHERE service=$1 AND beneficiary=$2 AND code=$3", o.Service, o.Chat, code)
		} else {
			if !b.partnerPromos() || !b.allowsDiscount(Plan{}, q.Percent) || strings.EqualFold(b.Promo, code) {
				return nil, errLimit
			}
			var r sql.Result
			r, e = tx.ExecContext(ctx, `INSERT INTO franchise_promos(service,beneficiary,code,percent)
    SELECT $1,$2,$3,$4 WHERE (SELECT count(*) FROM franchise_promos WHERE service=$1 AND beneficiary=$2)<100
    ON CONFLICT DO NOTHING`, o.Service, o.Chat, code, q.Percent)
			if e == nil {
				if n, _ := r.RowsAffected(); n != 1 {
					return nil, errors.New("Такой промокод уже есть или достигнут лимит в 100 кодов.")
				}
			}
		}
	case "withdraw":
		contact := strings.TrimSpace(q.Contact)
		if !telegramContact.MatchString(contact) || (q.Currency != "RUB" && q.Currency != "XTR") || len(q.Request) != 32 || !idRE.MatchString(q.Request) {
			return nil, errors.New("Укажите валюту и контакт Telegram в формате @username.")
		}
		list, err := balances(ctx, tx, o.Service, o.Chat)
		if err != nil {
			return nil, err
		}
		var amount int64
		for _, v := range list {
			if v.Currency == q.Currency {
				amount = v.Available
			}
		}
		if amount <= 0 || amount != q.Amount {
			return nil, ErrConflict
		}
		r, err := tx.ExecContext(ctx, `INSERT INTO franchise_payouts(id,service,beneficiary,currency,reference,amount,actor,state,contact)
   SELECT $1,$2,$3,$4,$5,$6,$7,'reserved',$8 WHERE NOT EXISTS(
   SELECT FROM franchise_payouts WHERE service=$2 AND beneficiary=$3 AND currency=$4 AND state='reserved')
   ON CONFLICT DO NOTHING`, uid(), o.Service, o.Chat, q.Currency, "tg-"+q.Request, amount, "telegram:"+b.Partner, contact)
		if err != nil {
			return nil, ErrUnavailable
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return nil, ErrConflict
		}
	default:
		return nil, ErrAccess
	}
	if e != nil {
		return nil, ErrUnavailable
	}
	list, e := balances(ctx, tx, o.Service, o.Chat)
	if e != nil {
		return nil, e
	}
	payouts, e := listPayouts(ctx, tx, o.Service, o.Chat)
	if e != nil {
		return nil, e
	}
	rows, e := tx.QueryContext(ctx, "SELECT code,percent FROM franchise_promos WHERE service=$1 AND beneficiary=$2 ORDER BY created_at DESC", o.Service, o.Chat)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer rows.Close()
	var promos []partnerPromo
	for rows.Next() {
		var p partnerPromo
		if rows.Scan(&p.Code, &p.Percent) != nil {
			return nil, ErrUnavailable
		}
		promos = append(promos, p)
	}
	if rows.Err() != nil || tx.Commit() != nil {
		return nil, ErrUnavailable
	}
	limit := 0
	if b.partnerPromos() {
		limit = min(b.MaxDiscount, b.Rate/100)
	}
	return obj{"Balances": list, "Payouts": payouts, "Promos": promos, "Rate": b.Rate, "Hold": b.Hold, "MaxDiscount": limit, "PromoUses": b.PromoUses}, nil
}

func listPayouts(ctx context.Context, tx *sql.Tx, id string, who int64) ([]Payout, error) {
	rows, e := tx.QueryContext(ctx, `SELECT id,beneficiary::text,currency,reference,state,amount,created_at,contact FROM franchise_payouts
 WHERE service=$1 AND ($2::bigint=0 OR beneficiary=$2) ORDER BY (state='reserved') DESC, created_at DESC LIMIT 100`, id, who)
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
