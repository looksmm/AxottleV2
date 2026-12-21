package nativeengine

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var sshGuardID = regexp.MustCompile(`^[a-f0-9]{32}$`)

func validSSHRequest(q readinessChange) bool {
	if q.ID == "" || q.Project == "" || q.SSHPort < 1 || q.SSHPort > 65535 || q.Confirm == "" {
		return false
	}
	if q.Action == "ssh_plan" {
		return q.GuardID == "" && len(q.Sources) == 0 && !q.Backup
	}
	if !sshGuardID.MatchString(q.GuardID) {
		return false
	}
	switch q.Action {
	case "ssh_status", "ssh_confirm":
		return len(q.Sources) == 0 && !q.Backup
	case "ssh_apply":
		if !q.Backup || len(q.Sources) == 0 || len(q.Sources) > 16 {
			return false
		}
		for i, ip := range q.Sources {
			if !ip.IsGlobalUnicast() || ip.Is4In6() || ip.Zone() != "" || slices.Contains(q.Sources[:i], ip) {
				return false
			}
		}
		return true
	}
	return false
}

type sshGuardResult struct {
	ID    string `json:"id"`
	Phase string `json:"phase"`
	SSH   int    `json:"ssh_port"`
	Until int64  `json:"rollback_at,omitempty"`
}

func sshReceipt(q readinessChange, res map[string]any) (sshGuardResult, bool) {
	var out sshGuardResult
	if res["error"] != nil || res["ok"] == false {
		return out, false
	}
	raw, err := json.Marshal(res)
	if err != nil || json.Unmarshal(raw, &out) != nil || out.SSH != q.SSHPort || !sshGuardID.MatchString(out.ID) {
		return out, false
	}
	if q.Action != "ssh_plan" && out.ID != q.GuardID {
		return out, false
	}
	switch out.Phase {
	case "ready":
		return out, q.Action == "ssh_plan" && out.ID == q.GuardID
	case "pending":
		return out, out.Until > 0
	case "confirmed", "restored":
		return out, q.Action == "ssh_confirm" || q.Action == "ssh_status"
	}
	return out, false
}

// The node and enrollment are read under locks immediately before enqueue.
// The task and its audit event must commit together. Never include a list of
// source IP addresses in the audit summary or forward raw shell output.
func (a *APIPlane) guardedSSH(w http.ResponseWriter, r *http.Request, op *Operator, q readinessChange) {
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	if !canCheckSecurity(op) || !op.Can("nodes.edit") {
		fail(403, "Недостаточно прав")
		return
	}
	if !validSSHRequest(q) {
		fail(400, "Проверьте параметры SSH")
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	var agent, name string
	var apiPort, sshPort int
	err = tx.QueryRowContext(ctx, `SELECT name,coalesce(node_port,0),coalesce(ssh_port,0) FROM nodes
 WHERE id=$1 AND project_id=$2 AND management_mode='axottle_managed' AND status='active' AND node_type<>'bot_runner'
 FOR UPDATE`, q.ID, q.Project).Scan(&name, &apiPort, &sshPort)
	if err == sql.ErrNoRows {
		fail(404, "Нет управляемой ноды")
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	if name != q.Confirm || sshPort != q.SSHPort || apiPort < 1 || apiPort > 65535 || apiPort == sshPort {
		fail(409, "Нода или порты изменились")
		return
	}
	err = tx.QueryRowContext(ctx, `SELECT id FROM agents WHERE node_id=$1 AND role='node' AND status='online'
 AND capabilities_json->'can_guard_ssh'='true'::jsonb AND last_heartbeat_at>=enrolled_at
 AND last_heartbeat_at BETWEEN clock_timestamp()-interval '120 seconds' AND clock_timestamp()+interval '30 seconds'
 FOR SHARE`, q.ID).Scan(&agent)
	if err == sql.ErrNoRows {
		fail(409, "Нет подтверждения от совместимого агента")
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	current, _, ok := a.authenticateOperator(r, tx)
	if !ok || current.ID != op.ID || !current.allowsResource(r, q.Project) || !canCheckSecurity(current) || !current.Can("nodes.edit") {
		fail(403, "Недостаточно прав")
		return
	}
	if q.Action == "ssh_plan" {
		q.GuardID = randomHex(16)
	}
	if q.Action == "ssh_apply" {
		var prepared bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM agent_tasks t JOIN audit_log l
 ON l.summary=t.id AND l.action='node.management.ssh_plan.queued' AND l.resource_id=t.node_id
 WHERE t.node_id=$1 AND t.agent_id=$2 AND t.kind='ufw.management.inspect'
 AND t.created_by=$3 AND l.metadata_json->>'project_id'=$4 AND t.status='succeeded'
 AND t.created_at>=clock_timestamp()-interval '10 minutes' AND t.result_json->>'phase'='ready'
 AND t.result_json->>'id'=$5 AND t.result_json->>'ssh_port'=$6)
 AND NOT EXISTS (SELECT FROM agent_tasks t WHERE t.node_id=$1 AND t.kind='ufw.management.apply'
 AND t.payload_json->'ssh_guard'->>'id'=$5)`, q.ID, agent, current.Username, q.Project, q.GuardID, strconv.Itoa(sshPort)).Scan(&prepared)
		if err != nil {
			storageFailure(w)
			return
		}
		if !prepared {
			fail(409, "Нужна новая проверка SSH")
			return
		}
	}
	step := strings.TrimPrefix(q.Action, "ssh_")
	kind := "ufw.management.inspect"
	if step == "apply" || step == "confirm" {
		kind = "ufw.management.apply"
	}
	payload := map[string]any{"axottle_expected_agent_id": agent, "node_port": apiPort, "ssh_port": sshPort,
		"deadline": time.Now().Unix() + 60, "ssh_guard": map[string]string{"step": step, "id": q.GuardID}}
	if step == "apply" {
		payload["ssh_sources"] = q.Sources
	}
	wire, err := json.Marshal(payload)
	task := "tk_" + randomHex(12)
	if err != nil || validateTaskSize(task, kind, wire) != nil {
		fail(400, "Проверьте параметры SSH")
		return
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_tasks(id,node_id,agent_id,kind,payload_json,status,created_by,created_at,updated_at)
 VALUES($1,$2,$3,$4,$5::jsonb,'pending',$6,clock_timestamp(),clock_timestamp())`, task, q.ID, agent, kind, string(wire), current.Username)
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_log
 (actor_type,actor_id,action,resource_type,resource_id,resource_name,summary,status,metadata_json,created_at)
 VALUES('admin',$1,$2,'node',$3,$4,$5,'ok',jsonb_build_object('project_id',$6::text,'ssh_port',$7::int),clock_timestamp())`,
			current.Username, "node.management."+q.Action+".queued", q.ID, name, task, q.Project, sshPort)
	}
	if err != nil || tx.Commit() != nil {
		storageFailure(w)
		return
	}
	_, res, _, err := a.waitAgentTask(ctx, q.ID, task, 65*time.Second)
	receipt, valid := sshReceipt(q, res)
	summary := task
	if valid && err == nil {
		summary += " " + receipt.Phase
	}
	a.recordAudit(ctx, current, "node.management."+q.Action, "node", q.ID, name, summary, err == nil && valid)
	if err != nil || !valid {
		fail(409, "Нет подтверждения от агента. Проверьте состояние SSH на ноде.")
		return
	}
	authorized, _, ok := a.authenticateOperator(r, nil)
	if !ok || authorized.ID != op.ID || !authorized.allowsResource(r, q.Project) || !canCheckSecurity(authorized) || !authorized.Can("nodes.edit") {
		fail(403, "Недостаточно прав")
		return
	}
	var same bool
	if err = a.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM nodes n JOIN agents a ON a.node_id=n.id AND a.role='node'
 WHERE n.id=$1 AND n.project_id=$2 AND n.status='active' AND n.management_mode='axottle_managed'
 AND a.id=$3 AND n.ssh_port=$4 AND n.name=$5)`, q.ID, q.Project, agent, sshPort, name).Scan(&same); err != nil || !same {
		fail(409, "Проверьте состояние и регистрацию ноды")
		return
	}
	writeJSON(w, 200, map[string]any{"project": q.Project, "node_id": q.ID, "action": q.Action, "task_id": task, "guard": receipt, "now": time.Now().Unix()})
}
