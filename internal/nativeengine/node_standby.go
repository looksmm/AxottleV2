package nativeengine

import (
	"context"
	"net/http"
)

// Only the wizard that installed this exact agent can leave registration pending.
// Never infer eligibility from a missing Remnawave UUID on an arbitrary server.
const pendingStandby = `
 SELECT n.id,n.name,n.ip,coalesce(n.domain,''),n.node_port,n.connection_id,n.config_profile_uuid,coalesce(n.country_code,''),a.id,
 coalesce(a.status='online' AND a.last_heartbeat_at>now()-interval '2 minutes',false)
 FROM nodes n JOIN agents a ON a.node_id=n.id
 WHERE n.project_id=$1 AND n.status='active' AND n.management_mode='axottle_managed' AND n.traffic_status='standby'
 AND n.remnawave_node_id IS NULL AND EXISTS (
 SELECT 1 FROM node_install_recipes r JOIN agent_enrollment_tokens t ON t.id=r.id AND t.node_id=r.node_id
 WHERE r.node_id=n.id AND r.mode='native_ssh' AND r.status='success' AND t.used_by_agent=a.id AND t.project_id=n.project_id
 AND r.params->>'deferred_registration'='true' AND r.params->>'ip'=n.ip
 AND r.params->>'connection_id'=n.connection_id AND r.params->>'node_port'=n.node_port::text)
 AND NOT EXISTS (SELECT 1 FROM node_install_recipes running WHERE running.node_id=n.id AND running.status='running')`

type reserveNode struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	IP             string `json:"ip"`
	Domain         string `json:"domain"`
	Port           int    `json:"node_port"`
	Connection     string `json:"connection_id"`
	Profile        string `json:"config_profile_uuid"`
	country, agent string
	Online         bool `json:"online"`
}

func (n *reserveNode) read(row interface{ Scan(...any) error }) error {
	return row.Scan(&n.ID, &n.Name, &n.IP, &n.Domain, &n.Port, &n.Connection, &n.Profile, &n.country, &n.agent, &n.Online)
}

func (a *APIPlane) handleStandby(w http.ResponseWriter, r *http.Request, op *Operator, project, action string) {
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	if !op.Can("nodes.edit") {
		fail(403, "Нужно право редактирования нод.")
		return
	}
	ctx := r.Context()
	if action == "standby" {
		rows, e := a.db.QueryContext(ctx, pendingStandby+" ORDER BY n.name,n.id", project)
		if e != nil {
			fail(500, "Не удалось получить резервные ноды.")
			return
		}
		defer rows.Close()
		list := []reserveNode{}
		for rows.Next() {
			var n reserveNode
			if n.read(rows) != nil {
				fail(500, "Ошибка чтения резервной ноды.")
				return
			}
			list = append(list, n)
		}
		if rows.Err() != nil {
			fail(500, "Не удалось получить резервные ноды.")
			return
		}
		resumable, err := a.resumeCandidates(ctx, project)
		if err != nil {
			storageFailure(w)
			return
		}
		writeJSON(w, 200, map[string]any{"nodes": list, "resumable": resumable})
		return
	}
	var req struct {
		Primary  bool     `json:"use_primary"`
		UFW      bool     `json:"allow_ufw_inbounds"`
		ID       string   `json:"id"`
		Profile  string   `json:"config_profile_uuid"`
		Inbounds []string `json:"active_inbounds"`
	}
	if decodeJSONLimit(r, &req, 64<<10) != nil || !agentIDPattern.MatchString(req.ID) || !req.Primary && (!agentIDPattern.MatchString(req.Profile) || len(req.Inbounds) < 1 || len(req.Inbounds) > 256) || req.Primary && (req.Profile != "" || len(req.Inbounds) != 0 || req.UFW) {
		fail(400, "Выберите резервную ноду, профиль и хотя бы один вход.")
		return
	}
	if req.UFW && !canCheckSecurity(op) {
		fail(403, "Нужно право управления безопасностью для изменения UFW.")
		return
	}
	select {
	case a.install.slots <- struct{}{}:
	default:
		fail(429, "Уже выполняются другие установки. Повторите позднее.")
		return
	}
	started := false
	defer func() {
		if !started {
			<-a.install.slots
		}
	}()
	var n reserveNode
	if n.read(a.db.QueryRowContext(ctx, pendingStandby+" AND n.id=$2", project, req.ID)) != nil || !n.Online {
		fail(409, "Нода недоступна или уже регистрируется. Обновите список и проверьте связь с агентом.")
		return
	}
	q := setupRequest{Primary: req.Primary, UFW: req.UFW, setupSSH: setupSSH{IP: n.IP}, Name: n.Name, Domain: n.Domain, DNS: "manual", Cert: "none", Mode: "create_new", NodePort: n.Port, Conn: n.Connection, Profile: req.Profile, Inbounds: req.Inbounds, Location: map[string]string{"country_code": n.country}}
	if !q.normalize() || !q.valid() {
		fail(422, "Проверьте параметры ноды в карточке.")
		return
	}
	j := &setupJob{registration: true, api: a, op: op, q: q, project: project, recipe: "nr_" + randomHex(12), node: n.ID, agent: n.agent, dns: a.install.dns(ctx, q)}
	if e := j.preparePanel(ctx); e != nil {
		fail(422, e.Error())
		return
	}
	if e := j.preparePrimary(ctx); e != nil {
		fail(422, e.Error())
		return
	}
	if e := j.reserveRegistration(ctx, n); e != nil {
		fail(409, "Нода изменилась или уже регистрируется. Обновите список.")
		return
	}
	started = true
	a.recordAudit(ctx, op, "node.register.start", "node", n.ID, n.Name, "Регистрация резервной ноды в Remnawave", true)
	go func() { defer func() { <-a.install.slots }(); j.run() }()
	writeJSON(w, 202, map[string]string{"id": j.node, "recipe_id": j.recipe, "status": "running"})
}

func (j *setupJob) reserveRegistration(ctx context.Context, before reserveNode) error {
	tx, e := j.api.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	// Serialize with the SSH wizard. Recheck state after the external profile lookup.
	if _, e = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext('axottle.node.setup'))"); e != nil {
		return e
	}
	var current reserveNode
	if e = current.read(tx.QueryRowContext(ctx, pendingStandby+" AND n.id=$2 FOR UPDATE OF n", j.project, j.node)); e != nil || current != before {
		return errSetupConflict
	}
	if e = j.recordSetup(ctx, tx, "register_standby"); e != nil {
		return e
	}
	return tx.Commit()
}
