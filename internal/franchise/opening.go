package franchise

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// An operator-attested export from the previous bot. No automatic discovery
// by names or Telegram handles. Never create an account from an export.
type legacyData struct {
	Bot    int64
	Cutoff time.Time
	Rows   []struct {
		Chat, Ref, Balance int64
		Rate               *int
		Days               int
	}
}

var errMigration = errors.New("Проверьте ID бота, дату отсечения и строки файла. Устраните расхождения перед переносом.")

func (a audience) migrate(ctx context.Context) (any, error) {
	d := a.Import
	if d.Bot <= 0 || d.Bot != a.botID || d.Cutoff.IsZero() || d.Cutoff.After(time.Now()) || len(d.Rows) == 0 || len(d.Rows) > 1000 {
		return nil, errMigration
	}
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: a.Action == "report"})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	seen := map[int64]bool{}
	rows := []obj{}
	ok := true
	for _, v := range d.Rows {
		if seen[v.Chat] || v.Chat <= 0 || v.Ref == v.Chat || v.Ref < 0 || v.Days < 0 || v.Days > 365 || v.Balance < 0 || v.Balance > 1e11 || v.Rate != nil && (*v.Rate < 0 || *v.Rate > 100) {
			return nil, errMigration
		}
		seen[v.Chat] = true
		var ref int64
		var rate *int
		var imported, parent, overlap bool
		err = tx.QueryRowContext(ctx, `SELECT coalesce(c.ref,0),personal_rate,
 EXISTS(SELECT FROM franchise_opening WHERE service=$1 AND chat=$2),
 EXISTS(SELECT FROM franchise_clients WHERE service=$1 AND chat=$3),
 EXISTS(SELECT FROM franchise_referrals r JOIN franchise_orders o ON o.id=r.order_id WHERE r.service=$1 AND r.recipient=$2 AND o.paid<=$4)
 OR EXISTS(SELECT FROM franchise_adjustments WHERE service=$1 AND chat=$2 AND at<=$4)
 FROM franchise_clients c WHERE c.service=$1 AND c.chat=$2`, a.ID, v.Chat, v.Ref, d.Cutoff).Scan(&ref, &rate, &imported, &parent, &overlap)
		state := "ready"
		switch {
		case errors.Is(err, sql.ErrNoRows):
			state = "missing"
		case err != nil:
			return nil, err
		case imported:
			state = "imported"
		case v.Ref != 0 && !parent:
			state = "parent"
		case ref != 0 && v.Ref != 0 && ref != v.Ref || rate != nil && v.Rate != nil && *rate != *v.Rate:
			state = "conflict"
		case overlap:
			state = "overlap"
		}
		if state != "ready" {
			ok = false
		}
		rows = append(rows, obj{"chat": v.Chat, "ref": ref, "source": v.Ref, "balance": v.Balance, "days": v.Days, "state": state})
	}
	digest := hash(string(Encode([]any{a.ID, a.actor, d, rows})))
	if a.Action == "report" {
		return obj{"rows": rows, "ready": ok, "request": digest}, nil
	}
	if !ok || a.Request != digest {
		return nil, errMigration
	}
	for _, v := range d.Rows {
		if _, err = tx.ExecContext(ctx, `UPDATE franchise_clients SET ref=coalesce(ref,nullif($3::bigint,0)),personal_rate=coalesce(personal_rate,$4) WHERE service=$1 AND chat=$2`, a.ID, v.Chat, v.Ref, v.Rate); err != nil {
			return nil, err
		}
		id := "opening-" + uid()
		if _, err = tx.ExecContext(ctx, `INSERT INTO franchise_opening(service,chat,id,cutoff,days) VALUES($1,$2,$3,$4,$5)`, a.ID, v.Chat, id, d.Cutoff, v.Days); err != nil {
			return nil, err
		}
		if v.Balance != 0 {
			if _, err = tx.ExecContext(ctx, `INSERT INTO franchise_adjustments(service,chat,request,amount,actor,reason) VALUES($1,$2,$3,$4,$5,'Входящий остаток')`, a.ID, v.Chat, id, v.Balance, a.actor); err != nil {
				return nil, err
			}
		}
		if v.Ref != 0 {
			var cycle bool
			if err = tx.QueryRowContext(ctx, `WITH RECURSIVE chain(chat) AS (SELECT $2::bigint UNION SELECT c.ref FROM chain p JOIN franchise_clients c ON c.chat=p.chat AND c.service=$1 WHERE c.ref IS NOT NULL)
 SELECT EXISTS(SELECT FROM chain WHERE chat=$3)`, a.ID, v.Ref, v.Chat).Scan(&cycle); err != nil || cycle {
				return nil, errMigration
			}
		}
	}
	return obj{"count": len(rows)}, tx.Commit()
}
