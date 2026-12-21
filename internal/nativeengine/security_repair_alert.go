package nativeengine

import (
	"context"
	"database/sql"
	"errors"
)

// One private owner channel serves the whole panel. Keep delivery state
// separate from grants so sending an alert never changes a node's revision.
const repairAlertKey = "security.alert.recovery.v1"

// ClaimRecoveryAlert reserves the current set of blocked revisions before
// network I/O. There is no queue of past incidents to replay after a pause.
func (p *AgentPlane) ClaimRecoveryAlert(ctx context.Context) (string, int, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()
	var locked bool
	if err = tx.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))", repairAlertKey).Scan(&locked); err != nil || !locked {
		return "", 0, err
	}
	// Each transition has a fresh random revision. Carry only the revisions
	// still present in the current inventory, including previously sent ones.
	// An unconfirmed reservation expires in five minutes even across restarts.
	id := randomHex(16)
	var count int
	err = tx.QueryRowContext(ctx, `WITH previous AS (
 SELECT value_json->'sent' AS sent, updated_at+
   CASE WHEN value_json ? 'batch' THEN interval '5 minutes' ELSE interval '15 minutes' END AS due
 -- Re-read a concurrent receipt after waiting for its row lock.
 FROM system_settings WHERE key=$1 FOR UPDATE
), current_blocks AS (
 SELECT s.value_json->>'revision' AS rev
 FROM system_settings s
 JOIN nodes n ON s.key=$2||n.id AND s.value_json->>'project'=n.project_id
 JOIN agents a ON a.node_id=n.id AND a.role='node' AND a.id=s.value_json->>'agent'
 WHERE n.status='active' AND n.management_mode='axottle_managed' AND n.node_type<>'bot_runner'
   AND s.value_json->>'state'='blocked' AND s.value_json->>'service' IN ('fail2ban','crowdsec')
   AND s.value_json->>'revision'<>''
   AND s.value_json->>'enrollment'=((extract(epoch FROM a.enrolled_at)*1000000)::bigint)::text
   AND NOT EXISTS (SELECT FROM previous WHERE due>now())
), summary AS (
 SELECT jsonb_object_agg(rev,true) AS observed,
   count(*) FILTER (WHERE NOT coalesce((SELECT sent FROM previous) ? rev,false)) AS pending
 FROM current_blocks
)
 INSERT INTO system_settings(key,value_json,updated_at)
 SELECT $1,jsonb_build_object('batch',$3::text,'observed',observed,'sent',(SELECT sent FROM previous)),clock_timestamp()
 FROM summary WHERE pending>0
 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=excluded.updated_at
 RETURNING (SELECT pending FROM summary)`, repairAlertKey, repairPrefix, id).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	if err = tx.Commit(); err != nil {
		return "", 0, err
	}
	return id, count, nil
}

func (p *AgentPlane) ConfirmRecoveryAlert(ctx context.Context, id string) error {
	result, err := p.db.ExecContext(ctx, `UPDATE system_settings
 SET value_json=jsonb_build_object('sent',value_json->'observed'),updated_at=clock_timestamp()
 WHERE key=$1 AND value_json->>'batch'=$2`, repairAlertKey, id)
	if err != nil {
		return err
	}
	if !oneSetupRow(result) {
		return errors.New("recovery alert reservation changed")
	}
	return nil
}
