package franchise

import (
	"context"
	"database/sql"
)

type ProjectPayout struct {
	Payout
	Service, Name, Bot string
	Revision           int64
}

type PayoutPage struct {
	Items          []ProjectPayout
	Pending, Total int64
}

// Keep the queue separate from the per-service summary, which intentionally
// returns only the most recent 100 records. Both counters use the same snapshot.
func (s Service) ProjectPayouts(ctx context.Context, pid, state string, page int) (PayoutPage, error) {
	out := PayoutPage{Items: []ProjectPayout{}}
	if pid == "" || (state != "reserved" && state != "paid" && state != "cancelled") || page < 0 || page > 1000000 {
		return out, ErrAccess
	}
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return out, ErrUnavailable
	}
	defer tx.Rollback()
	const scope = ` FROM franchise_payouts p JOIN franchise_services s ON s.id=p.service WHERE s.project_id=$1 AND s.deletion IS NULL`
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FILTER(WHERE p.state='reserved'),count(*) FILTER(WHERE p.state=$2)`+scope, pid, state).Scan(&out.Pending, &out.Total); err != nil {
		return out, ErrUnavailable
	}
	rows, err := tx.QueryContext(ctx, `SELECT p.id,p.beneficiary::text,p.currency,p.reference,p.state,p.amount,p.created_at,p.contact,
 s.id,coalesce(nullif(s.live->>'Name',''),s.draft->>'Name',''),s.username,s.revision`+scope+`
 AND p.state=$2 ORDER BY coalesce(p.resolved_at,p.created_at) DESC,p.id DESC LIMIT 10 OFFSET $3`, pid, state, page*10)
	if err != nil {
		return out, ErrUnavailable
	}
	defer rows.Close()
	for rows.Next() {
		var p ProjectPayout
		if err = rows.Scan(&p.ID, &p.Beneficiary, &p.Currency, &p.Reference, &p.State, &p.Amount, &p.Created, &p.Contact, &p.Service, &p.Name, &p.Bot, &p.Revision); err != nil {
			return out, ErrUnavailable
		}
		out.Items = append(out.Items, p)
	}
	if rows.Err() != nil {
		return out, ErrUnavailable
	}
	return out, nil
}
