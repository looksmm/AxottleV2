package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

type task struct {
	Node     string `json:"node_id"`
	ID       string `json:"task_id"`
	Kind     string `json:"kind"`
	Status   string `json:"status"`
	Revision string `json:"revision"`
	Eligible bool   `json:"eligible"`
}

var errChanged = errors.New("queue changed; review again before canceling")

func (r *report) reviewQueue(ctx context.Context, tx *sql.Tx, approval string) error {
	// Missing leases on running tasks are ambiguous. Leave them for manual review.
	q := `SELECT n.id,t.id,t.kind,t.status,coalesce(extract(epoch from t.updated_at)::text,''),
 t.finished_at IS NULL AND (t.status='pending' AND t.lease_expires_at IS NULL
 OR coalesce(t.lease_expires_at<=now(),false))
 FROM nodes n JOIN agent_tasks t ON t.node_id=n.id
 WHERE n.project_id=$1 AND n.status='removed' AND t.status IN ('pending','leased','running')
 ORDER BY n.id,t.id`
	if approval != "" {
		q += " FOR UPDATE OF n,t"
	}
	rows, err := tx.QueryContext(ctx, q, r.Project)
	if err != nil {
		return err
	}
	defer rows.Close()
	r.Queue = []task{}
	count := 0
	for rows.Next() {
		var t task
		if err = rows.Scan(&t.Node, &t.ID, &t.Kind, &t.Status, &t.Revision, &t.Eligible); err != nil {
			return err
		}
		r.Queue = append(r.Queue, t)
		if t.Eligible {
			count++
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if count == 0 {
		return nil
	}
	body, err := json.Marshal([]any{"cancel-removed-v1", r.Project, r.Queue})
	if err != nil {
		return err
	}
	r.Review = fmt.Sprintf("%x", sha256.Sum256(body))
	if approval == "" {
		return nil
	}
	if approval != r.Review {
		return errChanged
	}
	for _, t := range r.Queue {
		if !t.Eligible {
			continue
		}
		// Only terminal cancellation. No deletes, new jobs, lease renewal or retry.
		res, err := tx.ExecContext(ctx, `WITH changed AS (
    UPDATE agent_tasks t SET status='canceled',finished_at=now(),updated_at=now()
    FROM nodes n WHERE n.project_id=$1 AND n.id=$2 AND n.status='removed'
    AND t.node_id=n.id AND t.id=$3 AND t.status=$4 RETURNING t.id,t.node_id,t.kind)
   INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,summary,status,metadata_json)
   SELECT 'operator',session_user,'agent_task.cancel_removed','agent_task',id,
    'Закрыто задание удалённой ноды','success',
    jsonb_build_object('project_id',$1::text,'node_id',node_id,'kind',kind,'previous_status',$4::text,'review',$5::text)
   FROM changed`, r.Project, t.Node, t.ID, t.Status, r.Review)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n != 1 {
			return errChanged
		}
		r.Canceled++
	}
	r.Review = ""
	return nil
}
