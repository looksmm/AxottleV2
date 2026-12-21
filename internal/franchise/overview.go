package franchise

import (
	"context"
	"database/sql"
	"time"
)

// Overview is the directory projection. Merchant settings, payout history and
// partner contacts belong to the detail/inbox endpoints only.
type Overview struct {
	ID                                                 string
	Clients, NewClients, FirstOrders, Active, RUB, XTR int64
	Balances                                           []Balance
	Pending                                            int64
}

// Aggregate each source separately. Joining orders directly to access slots
// or payouts would multiply revenue when a client has multiple subscriptions.
const overviewSQL = `
WITH scope AS (
 SELECT id AS service, deletion IS NULL AS accepting
 FROM franchise_services WHERE project_id=$1 AND ($2='' OR id=$2)
), clients AS (
 SELECT service, count(*) total, count(*) FILTER (WHERE joined>now()-interval '30 days') recent
 FROM franchise_clients JOIN scope USING (service) GROUP BY service
), subscriptions AS (
 SELECT service, count(*) active FROM franchise_access JOIN scope USING (service)
 WHERE slot='main' AND expires>now() GROUP BY service
), buyers AS (
 SELECT service, chat, min(coalesce(paid, delivered)) FILTER (WHERE amount>0 AND delivered IS NOT NULL) first_paid,
 sum(amount-coalesce((SELECT sum(r.amount) FROM franchise_reversals r WHERE r.order_id=o.id),0))
   FILTER (WHERE currency='RUB' AND status='delivered') rub,
 sum(amount) FILTER (WHERE currency='XTR' AND status='delivered') stars
 FROM franchise_orders o JOIN scope USING (service)
 WHERE delivered IS NOT NULL OR status='delivered' GROUP BY service,chat
), sales AS (
 SELECT service,count(*) FILTER (WHERE first_paid>now()-interval '30 days') first_orders,
 sum(rub) rub,sum(stars) stars FROM buyers GROUP BY service
), requests AS (
 SELECT service,count(*) pending FROM franchise_payouts JOIN scope USING (service)
 WHERE accepting AND state='reserved' GROUP BY service
)
SELECT service, coalesce(total,0), coalesce(recent,0), coalesce(first_orders,0), coalesce(active,0),
 coalesce(rub,0), coalesce(stars,0), coalesce(pending,0)
FROM scope LEFT JOIN clients USING (service) LEFT JOIN subscriptions USING (service)
 LEFT JOIN sales USING (service) LEFT JOIN requests USING (service) ORDER BY service`

func (s Service) ProjectOverview(ctx context.Context, pid string) ([]Overview, error) {
	if pid == "" {
		return nil, ErrAccess
	}
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, ErrUnavailable
	}
	defer tx.Rollback()
	return readOverview(ctx, tx, pid, "")
}

// Both the directory and the individual summary use the same snapshot and
// accounting rules. Only service IDs selected in this project reach the ledger.
func readOverview(ctx context.Context, tx *sql.Tx, pid, id string) ([]Overview, error) {
	rows, err := tx.QueryContext(ctx, overviewSQL, pid, id)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer rows.Close()
	result := []Overview{}
	var ids []string
	for rows.Next() {
		var v Overview
		if rows.Scan(&v.ID, &v.Clients, &v.NewClients, &v.FirstOrders, &v.Active, &v.RUB, &v.XTR, &v.Pending) != nil {
			return nil, ErrUnavailable
		}
		result = append(result, v)
		ids = append(ids, v.ID)
	}
	if rows.Err() != nil {
		return nil, ErrUnavailable
	}
	if len(ids) == 0 {
		return result, nil
	}
	ledger, err := serviceBalances(ctx, tx, ids, 0)
	if err != nil {
		return nil, err
	}
	for i := range result {
		result[i].Balances = ledger[result[i].ID]
	}
	return result, nil
}

// BotStatus omits drafts, credentials and catalog data from background polling.
type BotStatus struct {
	ID                  string
	Revision, Published int64
	Running, Deleting   bool
	Last                *time.Time
	Fault               string
}

func (s Service) Status(ctx context.Context, pid string) ([]BotStatus, error) {
	if pid == "" {
		return nil, ErrAccess
	}
	rows, err := s.DB.QueryContext(ctx, `
 SELECT id,revision,coalesce(published,0),running,deletion IS NOT NULL,seen,
 concat_ws(' ',nullif(fault,''),nullif(media_fault,''))
 FROM franchise_services WHERE project_id=$1 ORDER BY id`, pid)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer rows.Close()
	items := []BotStatus{}
	for rows.Next() {
		var v BotStatus
		if rows.Scan(&v.ID, &v.Revision, &v.Published, &v.Running, &v.Deleting, &v.Last, &v.Fault) != nil {
			return nil, ErrUnavailable
		}
		items = append(items, v)
	}
	if rows.Err() != nil {
		return nil, ErrUnavailable
	}
	return items, nil
}
