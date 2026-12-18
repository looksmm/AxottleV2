package nativeengine

import (
	"context"

	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// A partial refresh changes only active_users. No user link, token or full
// upstream response is persisted by this reader.
type rwAccount struct{ ID, Name, Status string }

func readAccounts(ctx context.Context, base, token string) ([]rwAccount, int, error) {
	var rows []rwAccount
	seen := map[string]bool{}
	total, active := -1, 0
	for total < 0 || len(rows) < total {
		doc, code, err := fetchRemnawaveJSON(ctx, base, token, fmt.Sprintf("/api/users?start=%d&size=100", len(rows)))
		if err != nil || code != 200 {
			return nil, 0, errors.New("Не удалось получить список пользователей Remnawave")
		}
		r, _ := doc["response"].(map[string]any)
		count, ok := r["total"].(float64)
		users, list := r["users"].([]any)
		if !ok || !list || count < 0 || count > 250000 || float64(int(count)) != count || (total >= 0 && int(count) != total) || len(users) > 100 || len(users)+len(rows) > int(count) || (len(users) == 0 && count != 0) {
			return nil, 0, errors.New("Неполный ответ Remnawave")
		}
		total = int(count)
		for _, item := range users {
			m, _ := item.(map[string]any)
			id, _ := m["uuid"].(string)
			name, _ := m["username"].(string)
			status, _ := m["status"].(string)
			if id == "" || seen[id] || name == "" || status == "" {
				return nil, 0, errors.New("Неполная или повторная запись Remnawave")
			}
			seen[id] = true
			if status == "ACTIVE" {
				active++
			}
			rows = append(rows, rwAccount{id, name, status})
		}
	}
	return rows, active, nil
}

func (a *APIPlane) refreshAccounts(ctx context.Context, pid, id, revision string, full bool) error {
	_, base, token, rev, err := a.remnaSnapshot(ctx, pid, id)
	if err != nil || rev != revision || token == "" {
		return errors.New("Подключение изменилось или недоступно")
	}
	rows, active, err := readAccounts(ctx, base, token)
	if err != nil {
		return err
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var fresh bool
	if err = tx.QueryRowContext(ctx, `SELECT xmin::text=$3 FROM remnawave_connections WHERE id=$1 AND project_id=$2 FOR SHARE`, id, pid, revision).Scan(&fresh); err != nil || !fresh {
		return errors.New("Подключение изменилось")
	}
	if full {
		// Preserve existing IDs, presentation hashes and metadata. Replace only
		// after validating every page and taking a consistent connection lock.
		if rows == nil {
			rows = []rwAccount{}
		}
		raw, _ := json.Marshal(rows)
		_, err = tx.ExecContext(ctx, `WITH incoming AS (
    SELECT r->>'ID' AS uid,r->>'Name' AS username,r->>'Status' AS status FROM jsonb_array_elements($2::jsonb) r
  ), updated AS (
    UPDATE remnawave_users_snapshot s SET username=i.username,status=i.status,updated_at=now()
    FROM incoming i WHERE s.connection_id=$1 AND s.remnawave_user_id=i.uid RETURNING s.remnawave_user_id
  ), removed AS (
    DELETE FROM remnawave_users_snapshot s WHERE s.connection_id=$1 AND NOT EXISTS(SELECT FROM incoming WHERE uid=s.remnawave_user_id)
  )
  INSERT INTO remnawave_users_snapshot(id,connection_id,remnawave_user_id,username,status)
    SELECT gen_random_uuid()::text,$1,uid,username,status FROM incoming i WHERE NOT EXISTS(SELECT FROM updated WHERE remnawave_user_id=i.uid)`, id, string(raw))
		if err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE remnawave_user_sync SET active_users=$2,active_synced_at=now(),last_attempt_at=now(),last_error='',
 total_users=CASE WHEN $3 THEN $4 ELSE total_users END,total_synced_at=CASE WHEN $3 THEN now() ELSE total_synced_at END,
 list_synced_at=CASE WHEN $3 THEN now() ELSE list_synced_at END WHERE connection_id=$1`, id, active, full, len(rows))
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (a *APIPlane) dueAccounts(ctx context.Context) {
	// UPDATE ... SKIP LOCKED allows multiple cores to share a single queue.
	var id, project, rev string
	var full bool
	err := a.db.QueryRowContext(ctx, `WITH due AS (
 SELECT s.connection_id,c.project_id,c.xmin::text AS rev,
 (u.total_synced_at IS NULL OR NOT u.partial_enabled OR u.total_synced_at+make_interval(hours=>u.full_interval_hours)<=now()) AS full_sync
 FROM core_rw_schedule s JOIN remnawave_connections c ON c.id=s.connection_id JOIN remnawave_user_sync u USING(connection_id)
 WHERE s.enabled AND s.next_at<=now() AND coalesce(s.claimed_until,'-infinity')<now()
 ORDER BY s.next_at LIMIT 1 FOR UPDATE OF s SKIP LOCKED)
 UPDATE core_rw_schedule q SET claimed_until=now()+interval '3 minutes',last_operation='sync',outcome='running'
 FROM due WHERE q.connection_id=due.connection_id RETURNING q.connection_id,due.project_id,due.rev,due.full_sync`).Scan(&id, &project, &rev, &full)
	if err != nil {
		return
	}
	child, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	err = a.refreshAccounts(child, project, id, rev, full)
	finish, cancelFinish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelFinish()
	a.finishInspection(finish, id, "sync", err == nil)
}

func (a *APIPlane) finishInspection(ctx context.Context, id, action string, success bool) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if action == "sync" && !success {
		if _, err = tx.ExecContext(ctx, `UPDATE remnawave_user_sync SET last_attempt_at=now(),last_error='Ответ API не подтверждён. Предыдущий снимок сохранён.' WHERE connection_id=$1`, id); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE core_rw_schedule s SET claimed_until=NULL,outcome=CASE WHEN $2 THEN 'done' ELSE 'failed' END,
 next_at=CASE WHEN NOT enabled THEN NULL WHEN last_operation!='sync' THEN next_at
 WHEN NOT $2 THEN now()+interval '15 minutes' ELSE least(u.total_synced_at+make_interval(hours=>u.full_interval_hours),CASE WHEN u.partial_enabled THEN u.active_synced_at+make_interval(hours=>u.active_interval_hours) END) END
 FROM remnawave_user_sync u WHERE s.connection_id=u.connection_id AND s.connection_id=$1`, id, success)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (a *APIPlane) RunAccountSchedule(ctx context.Context) {
	if a == nil || a.HasEngine {
		return
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.dueAccounts(ctx)
		}
	}
}
