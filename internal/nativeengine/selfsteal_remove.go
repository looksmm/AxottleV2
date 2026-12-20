package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// Both mutations take the node row lock before inspecting the queue.
func checkSiteQueue(ctx context.Context, tx *sql.Tx, node string) error {
	var busy bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_tasks WHERE node_id=$1 AND (kind IN ('decoy.install','decoy.remove') OR (kind='webserver.config' AND payload_json->>'action'='site_rebind')) AND status IN ('pending','leased','running'))`, node).Scan(&busy)
	if err != nil {
		return err
	}
	if busy {
		return errSiteBusy
	}
	return nil
}

const removalDenied = "site removal is not enabled for this deployment on this node"
const removalUnconfirmed = "Агент не подтвердил удаление выбранного сайта. Запись сохранена."

func siteTaskError(w http.ResponseWriter, task, msg string) {
	code := http.StatusBadGateway
	if msg == removalDenied {
		code = http.StatusConflict
		msg = "Агент запретил удаление этого сайта. Проверьте привязку домена и разрешение allow_remove в локальной политике агента. Сайт сохранён."
	}
	writeJSON(w, code, map[string]string{"task_id": task, "error": msg})
}

var errSiteAgent = errors.New("Удаление недоступно. Дождитесь подключения агента этой ноды.")

func (a *APIPlane) scheduleSiteRemoval(ctx context.Context, project, node, id, actor string) (string, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var agent, slug string
	var cdn bool
	err = tx.QueryRowContext(ctx, `SELECT a.id, n.domain_config_json->>'yandex_cdn' IS NOT NULL FROM nodes n JOIN agents a ON a.node_id=n.id
 WHERE n.id=$1 AND n.project_id=$2 AND n.status<>'removed' AND n.management_mode IS DISTINCT FROM 'agentless' AND a.status='online'
 AND a.last_heartbeat_at>now()-interval '2 minutes' FOR UPDATE OF n`, node, project).Scan(&agent, &cdn)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errSiteAgent
	}
	if err != nil {
		return "", err
	}
	if cdn {
		return "", errSiteChanged
	}
	if err = checkSiteQueue(ctx, tx, node); err != nil {
		return "", err
	}
	err = tx.QueryRowContext(ctx, `SELECT t.slug FROM decoy_site_deployments d JOIN decoy_site_templates t ON t.id=d.template_id
 WHERE d.id=$1 AND d.node_id=$2 FOR UPDATE OF d`, id, node).Scan(&slug)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errSiteChanged
	}
	if err != nil {
		return "", err
	}
	task := "tk_" + randomHex(12)
	_, err = tx.ExecContext(ctx, `UPDATE decoy_site_deployments SET metadata_json=(metadata_json-'remove_error') ||
 jsonb_build_object('remove_task_id',$2::text),updated_at=now() WHERE id=$1`, id, task)
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_tasks(id,node_id,kind,payload_json,status,created_by)
 VALUES($1,$2,'decoy.remove',jsonb_build_object('deployment_id',$3::text,'slug',$4::text,'axottle_expected_agent_id',$5::text),'pending',$6)`, task, node, id, slug, agent, actor)
	if err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return task, nil
}

// The browser may already have disconnected. Only the authenticated callback
// for the exact pending removal may retire the deployment, in the same commit.
func finishSiteRemoval(ctx context.Context, tx *sql.Tx, node, task, status, raw, msg string) (string, error) {
	var id, slug, expected, agent string
	err := tx.QueryRowContext(ctx, `SELECT d.id,t.slug,q.payload_json->>'axottle_expected_agent_id',q.agent_id
 FROM agent_tasks q JOIN decoy_site_deployments d ON d.id=q.payload_json->>'deployment_id' AND d.node_id=q.node_id
 JOIN decoy_site_templates t ON t.id=d.template_id AND t.slug=q.payload_json->>'slug'
 WHERE q.id=$1 AND q.node_id=$2 AND d.metadata_json->>'remove_task_id'=$1 FOR UPDATE OF d`, task, node).Scan(&id, &slug, &expected, &agent)
	if errors.Is(err, sql.ErrNoRows) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	if status == "succeeded" {
		var result struct {
			Slug       string `json:"slug"`
			Deployment string `json:"deployment_id"`
			Path       string `json:"deployed_path"`
			Removed    *bool  `json:"removed"`
		}
		// removed=false is the agent's idempotent receipt for an already absent site.
		if expected != "" && agent == expected && json.Unmarshal([]byte(raw), &result) == nil && result.Slug == slug && result.Deployment == id && result.Path == "/var/lib/axottle/decoy-sites/"+slug+"/current" && result.Removed != nil {
			_, err = tx.ExecContext(ctx, `DELETE FROM decoy_site_deployments WHERE id=$1 AND node_id=$2`, id, node)
			return status, err
		}
		status, msg = "failed", removalUnconfirmed
		if _, err = tx.ExecContext(ctx, `UPDATE agent_tasks SET status='failed',error_message=$2 WHERE id=$1`, task, msg); err != nil {
			return status, err
		}
	}
	// Preserve the installed version and its independent HTTPS verification.
	reason := "Не удалось удалить сайт. Проверьте журнал задачи агента."
	if msg == removalDenied {
		reason = "Удаление запрещено локальной политикой агента (allow_remove)."
	}
	_, err = tx.ExecContext(ctx, `UPDATE decoy_site_deployments SET metadata_json=metadata_json ||
 jsonb_build_object('remove_error',$2::text),updated_at=now() WHERE id=$1`, id, reason)
	return status, err
}

func (a *APIPlane) handleDeleteDecoyDeployment(w http.ResponseWriter, r *http.Request, depID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.operate") || !op.Can("selfsteal.manage") {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return
	}
	ctx := r.Context()
	var node, domain string
	err := a.db.QueryRowContext(ctx, `SELECT coalesce(node_id,''),domain FROM decoy_site_deployments WHERE id=$1`, depID).Scan(&node, &domain)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "deployment not found"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	project, code := a.verifyNodeAccess(ctx, op, r, node)
	if code != 200 {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	task, err := a.scheduleSiteRemoval(ctx, project, node, depID, op.Username)
	if err != nil {
		if errors.Is(err, errSiteAgent) || errors.Is(err, errSiteBusy) || errors.Is(err, errSiteChanged) {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
		} else {
			storageFailure(w)
		}
		return
	}
	a.recordAudit(ctx, op, "selfsteal.delete", "node", node, domain, "Поставлена задача удаления SelfSteal "+task, true)
	w.Header().Set("X-Axottle-Engine", "native-go")
	_, _, msg, err := a.waitAgentTask(ctx, node, task, 12*time.Second)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		writeJSON(w, 202, map[string]string{"task_id": task, "status": "removing"})
	case err != nil:
		siteTaskError(w, task, msg)
	default:
		writeJSON(w, 200, map[string]any{"task_id": task, "ok": true, "id": depID})
	}
}
