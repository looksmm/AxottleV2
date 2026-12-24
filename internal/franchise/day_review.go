package franchise

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"
)

// A cancelled grant keeps its infinite retry and the original evidence.
// In particular, cancellation neither takes back time nor reverses money.
const reviewedDays = `SELECT l.*,coalesce(last.revision,0) AS version,
 CASE WHEN last.action IS NOT NULL THEN json_build_object('action',last.action,'actor',last.actor,'reason',last.reason,'at',last.at) END AS decision,
 (l.granted IS NULL AND l.days>0 AND l.paid>0 AND l.retry='infinity' AND last.action IS DISTINCT FROM 'cancelDays') AS review
 FROM (` + referralLedger + `) l LEFT JOIN LATERAL (
 SELECT revision,action,actor,reason,at FROM franchise_day_reviews
 WHERE service=l.service AND chat=l.recipient AND reward=l.order_id ORDER BY revision DESC LIMIT 1
 ) last ON true`

var errDayRetry = errors.New("Повтор начисления недоступен. Проверьте запуск франшизы, доступ клиента, ключи и незавершённые выдачи.")

func (a audience) reviewDays(ctx context.Context) error {
	reason := strings.TrimSpace(a.Reason)
	if a.Chat <= 0 || !idRE.MatchString(a.Reward) || a.ReviewVersion == nil || *a.ReviewVersion < 0 ||
		reason == "" || utf8.RuneCountInString(reason) > 250 {
		return errAudience
	}
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize against reversals (service lock), delivery and the bonus
	// worker (recipient lock). Read the ledger again after acquiring both.
	var running, banned bool
	err = tx.QueryRowContext(ctx, `SELECT running FROM franchise_services
 WHERE id=$1 AND project_id=$2 AND deletion IS NULL FOR SHARE`, a.ID, a.Project).Scan(&running)
	if err == nil {
		err = tx.QueryRowContext(ctx, `SELECT banned FROM franchise_clients
 WHERE service=$1 AND chat=$2 FOR NO KEY UPDATE`, a.ID, a.Chat).Scan(&banned)
	}
	var opening, saved bool
	if err == nil {
		err = tx.QueryRowContext(ctx, `SELECT payer IS NULL,targets IS NOT NULL FROM (`+reviewedDays+`) d
 WHERE service=$1 AND recipient=$2 AND order_id=$3 AND review AND version=$4`,
			a.ID, a.Chat, a.Reward, *a.ReviewVersion).Scan(&opening, &saved)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return errStale
	}
	if err != nil {
		return err
	}
	if a.Action == "retryDays" {
		// Two finite retries with targets for the same recipient would
		// wait on each other. Do not cut in front of a paid order either.
		var ready bool
		err = tx.QueryRowContext(ctx, `SELECT
 EXISTS(SELECT FROM franchise_access WHERE service=$1 AND chat=$2 AND slot='main')
 AND NOT EXISTS(SELECT FROM franchise_orders WHERE service=$1 AND chat=$2 AND status='paid')
 AND NOT EXISTS(SELECT FROM (`+referralLedger+`) b WHERE b.service=$1 AND b.recipient=$2 AND b.paid>0
 AND b.granted IS NULL AND b.targets IS NOT NULL AND isfinite(b.retry))`, a.ID, a.Chat).Scan(&ready)
		if err != nil {
			return err
		}
		if !ready || !running || banned || !saved {
			return errDayRetry
		}
	}
	if a.Action != "cancelDays" {
		// A manual confirmation is an accounting entry only. Only a retry
		// can trigger remote writes, via grantDays with the original dates.
		table, key, recipient := "franchise_referrals", "order_id", "recipient"
		if opening {
			table, key, recipient = "franchise_opening", "id", "chat"
		}
		change := "granted=now()"
		if a.Action == "retryDays" {
			change = "retry=now()"
		}
		res, err := tx.ExecContext(ctx, `UPDATE `+table+` SET `+change+` WHERE service=$1 AND `+recipient+`=$2
 AND `+key+`=$3 AND granted IS NULL AND retry='infinity'`, a.ID, a.Chat, a.Reward)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errStale
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO franchise_day_reviews(service,chat,reward,revision,action,actor,reason)
 VALUES($1,$2,$3,$4,$5,$6,$7)`, a.ID, a.Chat, a.Reward, *a.ReviewVersion+1, a.Action, a.actor, reason)
	if err != nil {
		return err
	}
	return tx.Commit()
}
