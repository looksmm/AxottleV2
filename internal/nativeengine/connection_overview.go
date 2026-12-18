package nativeengine

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
)

// Only local inventory is read on page load. Checking an external endpoint
// and refreshing its snapshots are explicit, separately authorised operations.
type connectionCounts struct {
	Nodes    int `json:"nodes"`
	Agents   int `json:"agents"`
	Pages    int `json:"pages"`
	Flows    int `json:"flows"`
	Services int `json:"services"`
	Backups  int `json:"backups"`
}

func connectionUses(ctx context.Context, tx *sql.Tx, id, project string) (c connectionCounts, err error) {
	err = tx.QueryRowContext(ctx, `SELECT
  (SELECT count(*) FROM nodes WHERE connection_id=$1),
  (SELECT count(*) FROM agents WHERE remnawave_connection_id=$1),
  (SELECT count(*) FROM subscription_page_instances WHERE remnawave_connection_id=$1),
  (SELECT count(*) FROM connection_bundles b WHERE b.project_id=$2 AND (nullif(active_version_id,'') IS NOT NULL OR EXISTS (SELECT FROM core_flow_apply_operations o WHERE o.flow_id=b.id AND o.status='reconciliation_required'))),
  (SELECT count(*) FROM service_identities WHERE connection_id=$1)
   +(SELECT count(*) FROM core_flow_system_squads WHERE connection_id=$1)
   +(SELECT count(*) FROM health_service_users WHERE connection_id=$1)
   +(SELECT count(*) FROM axottle_fork_xray_points WHERE connection=$1)
   +(SELECT count(*) FROM franchise_services WHERE project_id=$2 AND live IS NOT NULL),
  (SELECT count(*) FROM remnawave_backup_profiles WHERE connection_id=$1)`, id, project).Scan(&c.Nodes, &c.Agents, &c.Pages, &c.Flows, &c.Services, &c.Backups)
	return
}

func (a *APIPlane) connectionOverview(w http.ResponseWriter, r *http.Request, id string) {
	op, ok := a.requireAny(w, r, "remnawave.view")
	if !ok {
		return
	}
	project, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	var revision string
	var nodes int
	var users, total sql.NullInt64
	var at sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT c.xmin::text, (SELECT count(*) FROM remnawave_nodes_snapshot WHERE connection_id=c.id),
  u.total_users,u.active_users,u.total_synced_at
 FROM remnawave_connections c LEFT JOIN remnawave_user_sync u ON u.connection_id=c.id WHERE c.id=$1 AND c.project_id=$2`, id, project).Scan(&revision, &nodes, &total, &users, &at)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "connection unavailable"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	counts, err := connectionUses(ctx, tx, id, project)
	if err != nil {
		storageFailure(w)
		return
	}
	out := map[string]any{"connection_id": id, "project_id": project, "revision": revision, "snapshot_nodes": nodes, "dependencies": counts, "can_remove": op.Can("remnawave.manage") && counts == (connectionCounts{})}
	if at.Valid && total.Valid {
		out["users_at"] = at.Time
		out["total_users"] = total.Int64
	}
	if users.Valid && at.Valid {
		out["active_users"] = users.Int64
	}
	writeJSON(w, 200, out)
}
