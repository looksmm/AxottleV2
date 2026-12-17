package nativeengine

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/looksmm/axottle/internal/tcprelay"
)

func resolveRelay(ctx context.Context, db tcprelay.Rows, project, conn, ip string, port, limit int, target string) (tcprelay.Config, error) {
	options, err := tcprelay.Targets(ctx, db, project, conn)
	if err != nil {
		return tcprelay.Config{}, errors.New("Не удалось проверить действующие входы")
	}
	for _, opt := range options {
		if opt.ID != target {
			continue
		}
		cfg := tcprelay.Config{ListenIP: ip, Port: port, TargetIP: opt.IP, ServerName: opt.Domain, Limit: limit}
		if cfg.Valid() {
			return cfg, nil
		}
	}
	return tcprelay.Config{}, tcprelay.ErrBinding
}

func saveRelay(ctx context.Context, tx *sql.Tx, id, target string, c tcprelay.Config) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO core_tcp_relays(node_id,target_id,listen_ip,port,target_ip,server_name,max_connections,state)
 VALUES($1,$2,$3,$4,$5,$6,$7,'pending') ON CONFLICT(node_id) DO UPDATE SET
 target_id=$2,listen_ip=$3,port=$4,target_ip=$5,server_name=$6,max_connections=$7,state='pending',updated_at=now()`,
		id, target, c.ListenIP, c.Port, c.TargetIP, c.ServerName, c.Limit)
	return err
}

func (j *setupJob) installRelay(ctx context.Context) error { return j.changeRelay(ctx, "relay-verify") }

func (j *setupJob) changeRelay(ctx context.Context, action string) error {
	// Keep the project-wide apply lock on a separate connection. The intent
	// must survive a disconnected browser or a Core restart during a systemd job.
	lock, err := j.api.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer lock.Rollback()
	var held bool
	if err = lock.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended($1,84))", j.project).Scan(&held); err != nil || !held {
		return errors.New("Дождитесь завершения операции Flow или Relay и повторите проверку")
	}
	tx, err := j.api.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var c tcprelay.Config
	var target, state string
	var ssh int
	err = tx.QueryRowContext(ctx, `SELECT r.target_id,r.listen_ip,r.port,r.target_ip,r.server_name,r.max_connections,r.state,n.connection_id,n.ip,n.ssh_port,a.id
 FROM core_tcp_relays r JOIN nodes n ON n.id=r.node_id
 JOIN agents a ON a.node_id=n.id AND a.role='node' AND a.status='online' AND a.last_heartbeat_at>now()-interval '2 minutes'
 WHERE n.id=$1 AND n.project_id=$2 AND n.status='active' AND n.management_mode='axottle_managed' AND n.node_type='relay'
 AND n.runtime_mode='systemd_relay' AND coalesce(n.remnawave_node_id,'')='' AND ($3='' OR a.id=$3)
 ORDER BY a.last_heartbeat_at DESC LIMIT 1 FOR UPDATE OF r`, j.node, j.project, j.agent).Scan(&target, &c.ListenIP, &c.Port, &c.TargetIP, &c.ServerName, &c.Limit, &state, &j.q.Conn, &j.q.IP, &ssh, &j.agent)
	if err != nil {
		return errors.New("Для управления Relay нужен зарегистрированный агент в сети")
	}
	var busy bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM agent_tasks WHERE node_id=$1 AND kind IN ('relay.apply','relay.remove') AND status IN ('pending','leased','running'))`, j.node).Scan(&busy)
	if err != nil || busy {
		return errors.New("Дождитесь подтверждения предыдущей операции агента")
	}
	removing := action == "relay-remove"
	if removing {
		if state == "disabled" {
			return nil
		}
		var used bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM connection_bundles b JOIN flow_generated_resources f ON f.bundle_id=b.id AND f.version_id=b.active_version_id
   WHERE b.project_id=$1 AND f.metadata_json->>'tcp_relay_id'=$2) OR EXISTS(SELECT FROM core_flow_apply_operations WHERE project_id=$1 AND status='reconciliation_required')`, j.project, j.node).Scan(&used)
		if err != nil || used {
			return errors.New("Сначала переведите связанные Flow на другой вход и примените изменения")
		}
	} else {
		if state == "removing" {
			return errors.New("Завершите отключение Relay")
		}
		if state != "disabled" {
			j.q.NodePort, j.q.RelayLimit, j.q.RelayTarget = c.Port, c.Limit, target
		}
		if ssh == j.q.NodePort {
			return errors.New("Порт занят SSH")
		}
		next, e := resolveRelay(ctx, tx, j.project, j.q.Conn, j.q.IP, j.q.NodePort, j.q.RelayLimit, j.q.RelayTarget)
		if e != nil {
			return e
		}
		if state != "disabled" && c != next {
			return tcprelay.ErrBinding
		}
		if state == "disabled" {
			c = next
			if err = saveRelay(ctx, tx, j.node, j.q.RelayTarget, c); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE nodes SET node_port=$2,updated_at=now() WHERE id=$1`, j.node, c.Port); err != nil {
				return err
			}
		}
	}
	// Commit the intent before waiting for the agent. Lost confirmations can
	// only retry the same pair. A pending removal cannot enter a new Flow.
	if removing {
		if _, err = tx.ExecContext(ctx, `UPDATE core_tcp_relays SET state='removing',updated_at=now() WHERE node_id=$1`, j.node); err != nil {
			return err
		}
	}
	// Hold the project lock while the agent performs the change.
	if err = tx.Commit(); err != nil {
		return err
	}
	kind, final, flag := "relay.apply", "verified", "verified"
	if removing {
		kind, final, flag = "relay.remove", "disabled", "removed"
	}
	result, e := j.task(ctx, kind, map[string]any{"listen_ip": c.ListenIP, "port": c.Port, "target_ip": c.TargetIP, "server_name": c.ServerName, "limit": c.Limit}, "")
	if e == nil && result[flag] != true {
		e = errors.New("Агент не подтвердил операцию Relay")
	}
	if e == nil && !removing {
		e = j.api.install.verifyRelay(ctx, c)
	}
	if e != nil {
		return e
	}
	if _, err = lock.ExecContext(ctx, `UPDATE core_tcp_relays SET state=$2,updated_at=now() WHERE node_id=$1`, j.node, final); err != nil {
		return err
	}
	return lock.Commit()
}

func (a *APIPlane) handleRelay(w http.ResponseWriter, r *http.Request, op *Operator, pid, action string) {
	var q struct {
		ID     string `json:"node_id"`
		Conn   string `json:"connection_id"`
		Target string `json:"target_id"`
		Port   int    `json:"port"`
		Limit  int    `json:"limit"`
	}
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	if decodeJSONLimit(r, &q, 2048) != nil {
		fail(400, "Проверьте параметры Relay")
		return
	}
	ctx := r.Context()
	if action == "relay-targets" && agentIDPattern.MatchString(q.Conn) {
		items, err := tcprelay.Targets(ctx, a.db, pid, q.Conn)
		if err != nil {
			storageFailure(w)
			return
		}
		writeJSON(w, 200, map[string]any{"targets": items})
		return
	}
	if !agentIDPattern.MatchString(q.ID) || !op.Can("nodes.edit") {
		fail(403, "Нужны права на изменение ноды")
		return
	}
	if action == "relay-status" {
		var item struct {
			Target string `json:"target_id"`
			Conn   string `json:"connection_id"`
			State  string `json:"state"`
			tcprelay.Config
			Updated time.Time  `json:"updated_at"`
			Checked *time.Time `json:"checked_at,omitempty"`
			Healthy *bool      `json:"healthy,omitempty"`
		}
		err := a.db.QueryRowContext(ctx, `SELECT r.target_id,n.connection_id,r.state,r.listen_ip,r.port,r.target_ip,r.server_name,r.max_connections,r.updated_at,
  w.finished_at, w.status='succeeded' AND coalesce(w.result_json->>'verified','false')='true'
  FROM core_tcp_relays r JOIN nodes n ON n.id=r.node_id
  LEFT JOIN LATERAL (SELECT t.finished_at,t.status,t.result_json FROM agent_tasks t
    WHERE t.node_id=n.id AND t.kind='relay.inspect' AND t.created_by='axottle-watch'
    AND t.created_at>=r.updated_at AND t.finished_at IS NOT NULL
    ORDER BY t.created_at DESC LIMIT 1) w ON true
  WHERE n.project_id=$1 AND n.id=$2 AND n.node_type='relay' AND n.status='active'`, pid, q.ID).Scan(&item.Target, &item.Conn, &item.State, &item.ListenIP, &item.Port, &item.TargetIP, &item.ServerName, &item.Limit, &item.Updated, &item.Checked, &item.Healthy)
		if err != nil {
			fail(404, "Relay не найден")
			return
		}
		writeJSON(w, 200, item)
		return
	}
	if a.install == nil || a.agents == nil {
		fail(503, "Служба установки недоступна")
		return
	}
	if action != "relay-verify" && action != "relay-remove" {
		fail(400, "Неизвестная операция")
		return
	}
	job := setupJob{api: a, project: pid, node: q.ID, op: op, q: setupRequest{NodePort: q.Port, RelayLimit: q.Limit, RelayTarget: q.Target}}
	e := job.changeRelay(ctx, action)
	a.recordAudit(ctx, op, action, "node", q.ID, "", "Управление TCP-ретранслятором", e == nil)
	if e != nil {
		fail(409, e.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
