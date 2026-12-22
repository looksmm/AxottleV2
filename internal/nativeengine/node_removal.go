package nativeengine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// A node card, its Remnawave registration and its server are separate
// resources. Never resolve a DELETE target from a submitted name or address.
type nodeRemoval struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Address       string   `json:"address"`
	Domain        string   `json:"domain"`
	Agent         bool     `json:"agent"`
	Blockers      []string `json:"blockers"`
	RemoteID      string   `json:"remote_id"`
	RemoteName    string   `json:"remote_name"`
	RemoteAddress string   `json:"remote_address"`
	RemoteBlocker string   `json:"remote_blocker"`
	ProfileHosts  int      `json:"profile_hosts"`
	connection    string
}

type removalConfirmation struct {
	Name          string `json:"confirm_name"`
	Address       string `json:"address"`
	RemoteID      string `json:"remote_id"`
	RemoteName    string `json:"remote_name"`
	RemoteAddress string `json:"remote_address"`
}

func (a *APIPlane) handleNodeRemoval(w http.ResponseWriter, r *http.Request, id string, apply bool) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	mode := r.URL.Query().Get("remnawave")
	remote := apply && mode == "true"
	if !op.Can("nodes.delete") || !op.Can("nodes.view") || remote && !op.Can("remnawave.manage") {
		fail(403, "Недостаточно прав для удаления ноды.")
		return
	}
	project, code := a.verifyNodeAccess(r.Context(), op, r, id)
	if code != 200 {
		fail(code, "Карточка недоступна. Обновите список нод.")
		return
	}
	var confirm removalConfirmation
	if apply {
		if (r.URL.RawQuery != "" && r.URL.RawQuery != "remnawave=true" && r.URL.RawQuery != "remnawave=false") || decodeJSONLimit(r, &confirm, 4096) != nil || confirm.Name == "" {
			fail(400, "Подтвердите удаление названием ноды в её карточке.")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		fail(503, "База данных недоступна.")
		return
	}
	defer tx.Rollback()
	lock := ""
	if apply {
		var ready bool
		err = tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,84)) AND pg_try_advisory_xact_lock(hashtext('axottle.node.setup'))`, project).Scan(&ready)
		if err != nil || !ready {
			fail(409, "Дождитесь завершения установки или применения Flow и повторите проверку.")
			return
		}
		lock = " FOR UPDATE"
	}
	n := nodeRemoval{ID: id, Blockers: []string{}}
	err = tx.QueryRowContext(ctx, `SELECT name,coalesce(ip,''),coalesce(domain,''),coalesce(connection_id,''),coalesce(remnawave_node_id,'')
 FROM nodes WHERE id=$1 AND project_id=$2 AND status<>'removed'`+lock, id, project).Scan(&n.Name, &n.Address, &n.Domain, &n.connection, &n.RemoteID)
	if errors.Is(err, sql.ErrNoRows) {
		fail(404, "Карточка уже удалена или недоступна.")
		return
	}
	if err != nil || n.checkUse(ctx, tx, project) != nil {
		fail(503, "Не удалось проверить связи ноды. Повторите проверку.")
		return
	}
	if apply {
		if confirm.Name != n.Name || confirm.Address != n.Address || confirm.RemoteID != n.RemoteID || remote && n.RemoteID == "" {
			fail(409, "Карточка изменилась. Проверьте ноду заново.")
			return
		}
		if len(n.Blockers) > 0 {
			fail(409, strings.Join(n.Blockers, " "))
			return
		}
	}
	var job *setupJob
	if n.RemoteID != "" && (!apply || remote) {
		if !op.Can("remnawave.manage") {
			n.RemoteBlocker = "Для удаления из Remnawave нужны права на управление подключением."
		} else {
			job = n.inspectRemote(ctx, tx, a, project, apply)
		}
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	w.Header().Set("Cache-Control", "no-store")
	if !apply {
		writeJSON(w, 200, n)
		return
	}
	action := "node.remove_local"
	if remote {
		if n.RemoteBlocker != "" {
			fail(409, n.RemoteBlocker)
			return
		}
		if job == nil || confirm.RemoteName != n.RemoteName || confirm.RemoteAddress != n.RemoteAddress {
			fail(409, "Запись Remnawave изменилась. Проверьте её заново.")
			return
		}
		action = "node.remove_remnawave"
	}
	// Stage local writes first. Roll them back unless the remote removal was
	// observed. A retry after a network interruption can finish locally.
	if err = n.stage(ctx, tx, remote); err != nil {
		fail(500, "Не удалось подготовить удаление. Обновите карточку.")
		return
	}
	if remote {
		if err = job.removeRemoteNode(ctx, n.RemoteID); err != nil {
			tx.Rollback()
			a.recordAudit(r.Context(), op, action, "node", id, n.Name, err.Error(), false)
			fail(502, err.Error())
			return
		}
	}
	if err = tx.Commit(); err != nil {
		fail(503, "Проверьте состояние в обеих панелях. Если запись Remnawave уже удалена, уберите только карточку Axottle.")
		return
	}
	if p := a.agents; p != nil && n.Agent {
		p.mu.Lock()
		for key, ident := range p.authCache {
			if ident.NodeID == id {
				delete(p.authCache, key)
			}
		}
		p.mu.Unlock()
	}
	a.recordAudit(r.Context(), op, action, "node", id, n.Name, "Карточка удалена из Axottle", true)
	writeJSON(w, 200, map[string]any{"ok": true, "id": id, "remnawave_deleted": remote})
}

func (n *nodeRemoval) checkUse(ctx context.Context, tx *sql.Tx, project string) error {
	var flows, pools, relay, install, service, task, bot bool
	err := tx.QueryRowContext(ctx, `SELECT
 EXISTS(SELECT FROM agents WHERE node_id=$1),
 EXISTS(SELECT FROM node_config_contributions WHERE node_id=$1 AND status='active') OR
 EXISTS(SELECT FROM connection_bundles c WHERE c.project_id=$2 AND c.status<>'archived' AND c.work_state<>'archived' AND (
   EXISTS(SELECT FROM connection_bundle_nodes WHERE node_id=$1 AND bundle_id=c.id) OR
   EXISTS(SELECT FROM flow_graphs g JOIN flow_blocks b ON b.graph_id=g.id
     WHERE g.bundle_id=c.id AND g.version_id IN (c.active_version_id,c.draft_version_id)
     AND position(to_json($1::text)::text in b.data_json::text)>0))),
 EXISTS(SELECT FROM node_group_members WHERE node_id=$1) OR EXISTS(SELECT FROM node_groups WHERE project_id=$2 AND position(to_json($1::text)::text in graph_json::text)>0),
 EXISTS(SELECT FROM core_tcp_relays WHERE (node_id=$1 OR target_id=$1) AND state<>'disabled' AND NOT
  (node_id=$1 AND state='pending' AND NOT EXISTS(SELECT FROM agents WHERE node_id=$1)
    AND NOT EXISTS(SELECT FROM node_install_recipes WHERE node_id=$1 AND status='running')
    AND NOT EXISTS(SELECT FROM agent_tasks WHERE node_id=$1 AND kind='relay.apply'))),
 EXISTS(SELECT FROM node_install_recipes WHERE node_id=$1 AND status='running'),
 EXISTS(SELECT FROM system_settings WHERE (key LIKE 'delivery.sub.v1.%' OR key LIKE 'delivery.target.v1.%') AND value_json->>'node'=$1) OR
 EXISTS(SELECT FROM haproxy_park_resources WHERE node_id=$1) OR EXISTS(SELECT FROM subscription_page_instances WHERE node_id=$1 AND status NOT IN ('deleted','removed')),
 EXISTS(SELECT FROM agent_tasks WHERE node_id=$1 AND status IN ('leased','running') AND lease_expires_at>now()),
 EXISTS(SELECT FROM franchise_services WHERE project_id=$2 AND running AND live->>'Node'=$1)`, n.ID, project).Scan(&n.Agent, &flows, &pools, &relay, &install, &service, &task, &bot)
	if err != nil {
		return err
	}
	if flows {
		n.Blockers = append(n.Blockers, "Сначала уберите ноду из связанных Flow и их черновиков.")
	}
	if pools {
		n.Blockers = append(n.Blockers, "Сначала уберите ноду из пулов.")
	}
	if relay {
		n.Blockers = append(n.Blockers, "Сначала отключите связанные TCP-ретрансляторы.")
	}
	if install || task {
		n.Blockers = append(n.Blockers, "Дождитесь завершения установки или задачи агента.")
	}
	if bot {
		n.Blockers = append(n.Blockers, "Сначала перенесите бота франшизы на другую ноду.")
	}
	if service {
		n.Blockers = append(n.Blockers, "Перенесите связанный HAProxy или страницу подписки.")
	}
	return nil
}

const cancelRemovedTasks = `UPDATE agent_tasks t SET status='canceled',finished_at=now(),
 updated_at=now(),lease_expires_at=NULL,error_message='Нода удалена из панели. Задача отменена.'
 WHERE t.status IN ('pending','leased','running') AND t.finished_at IS NULL`

func (n *nodeRemoval) stage(ctx context.Context, tx *sql.Tx, remote bool) error {
	result, err := tx.ExecContext(ctx, `UPDATE nodes SET status='removed',updated_at=now(),
 remnawave_deleted_at=CASE WHEN $2 THEN now() ELSE remnawave_deleted_at END WHERE id=$1 AND status<>'removed'`, n.ID, remote)
	if err != nil || !oneSetupRow(result) {
		return errors.New("node changed")
	}
	for _, q := range []string{
		`UPDATE agent_enrollment_tokens SET revoked_at=now() WHERE node_id=$1 AND revoked_at IS NULL`,
		`UPDATE agents SET auth_token_hash='',auth_token_prefix='',status='offline',updated_at=now() WHERE node_id=$1`,
		cancelRemovedTasks + " AND t.node_id=$1",
		`DELETE FROM core_tcp_relays WHERE node_id=$1 AND state='pending'`,
	} {
		if _, err = tx.ExecContext(ctx, q, n.ID); err != nil {
			return err
		}
	}
	if remote {
		_, err = tx.ExecContext(ctx, `DELETE FROM remnawave_nodes_snapshot WHERE connection_id=$1 AND remnawave_node_id=$2`, n.connection, n.RemoteID)
	}
	return err
}

var removalUUID = regexp.MustCompile("(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$")

type removalRemote struct {
	UUID, Name, Address                   string
	IsConnected, IsConnecting, IsDisabled *bool
	ConfigProfile                         struct{ ActiveConfigProfileUuid string }
}

func (j *setupJob) lookupRemoval(ctx context.Context, id string) (*removalRemote, error) {
	var rows []removalRemote
	err := j.remote(ctx, "/nodes", nil, &rows)
	if err != nil || rows == nil {
		return nil, errors.New("Не удалось получить список нод Remnawave.")
	}
	var found *removalRemote
	for i := range rows {
		if rows[i].UUID == "" {
			return nil, errors.New("Неполный список нод Remnawave.")
		}
		if strings.EqualFold(rows[i].UUID, id) {
			found = &rows[i]
		}
	}
	return found, nil
}

func (n *nodeRemoval) inspectRemote(ctx context.Context, tx *sql.Tx, a *APIPlane, project string, apply bool) *setupJob {
	n.RemoteBlocker = "Не удалось проверить подключение Remnawave. Проверьте раздел «Подключения»."
	if a.install == nil || a.install.rw == nil || n.connection == "" || !removalUUID.MatchString(n.RemoteID) {
		return nil
	}
	var base, stored string
	query := `SELECT api_url,api_token_encrypted FROM remnawave_connections WHERE project_id=$1 AND id=$2`
	if apply {
		query += " FOR SHARE"
	}
	if tx.QueryRowContext(ctx, query, project, n.connection).Scan(&base, &stored) != nil {
		return nil
	}
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	token, err := a.Secrets.RemnawaveToken(ctx, n.connection, stored)
	if err != nil || token == "" || !setupPanelURL(base, strings.TrimSpace(os.Getenv("AXOTTLE_REMNAWAVE_CACHE_LISTEN"))) {
		return nil
	}
	job := &setupJob{api: a, panel: strings.TrimSuffix(base, "/api") + "/api", token: token}
	row, err := job.lookupRemoval(ctx, n.RemoteID)
	if err != nil {
		n.RemoteBlocker = err.Error()
		return nil
	}
	if row == nil {
		n.RemoteBlocker = "Записи уже нет в Remnawave. Удалите только карточку Axottle."
		return nil
	}
	n.RemoteName, n.RemoteAddress = row.Name, row.Address
	match := func(s string) bool {
		return s != "" && strings.EqualFold(strings.TrimSuffix(s, "."), strings.TrimSuffix(row.Address, "."))
	}
	if row.Name == "" || row.Address == "" || (!match(n.Address) && !match(n.Domain)) {
		n.RemoteBlocker = "Адрес в Remnawave отличается. Проверьте привязку ноды."
		return nil
	}
	if row.IsDisabled == nil || !*row.IsDisabled || row.IsConnected == nil || *row.IsConnected || row.IsConnecting == nil || *row.IsConnecting {
		n.RemoteBlocker = "Сначала отключите ноду в Remnawave и дождитесь отключения."
		return nil
	}
	var direct int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FILTER(WHERE $2<>'' AND raw_json#>>'{inbound,configProfileUuid}'=$2),
 count(*) FILTER(WHERE node_ref=$3 OR position(to_json($3::text)::text in raw_json::text)>0)
 FROM remnawave_hosts_snapshot WHERE connection_id=$1`, n.connection, row.ConfigProfile.ActiveConfigProfileUuid, n.RemoteID).Scan(&n.ProfileHosts, &direct); err != nil {
		return nil
	}
	if direct > 0 {
		n.RemoteBlocker = fmt.Sprintf("Сначала отвяжите хосты, назначенные непосредственно этой ноде (%d).", direct)
		return nil
	}
	n.RemoteBlocker = ""
	return job
}

// Remnawave 3.4 returns 204 while the stop/delete job is still queued.
func (j *setupJob) removeRemoteNode(ctx context.Context, id string) error {
	if err := j.remoteMethod(ctx, http.MethodDelete, "/nodes/"+id, nil, nil); err != nil {
		return fmt.Errorf("Удаление не подтверждено. Карточка сохранена. %w", err)
	}
	for _, pause := range []time.Duration{0, 200 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second} {
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
		row, err := j.lookupRemoval(ctx, id)
		if err != nil {
			break
		}
		if row == nil {
			return nil
		}
	}
	return errors.New("Remnawave принял запрос, но удаление ещё не подтверждено. Обновите проверку через несколько секунд. Карточка сохранена.")
}
