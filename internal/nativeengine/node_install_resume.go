package nativeengine

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// Only the enrolled agent may resume before registration. A canceled lease
// requires fresh evidence from the node before the recipe can be reopened.
// A CDN step can fail before a task is queued, or after the agent has
// completed it. Pin the task when present, otherwise the original recipe.
const resumeKey = `coalesce(t.id,nullif(r.params->>'cdn_task_id',''),r.id)`
const resumeByID = " AND r.id=$2 AND " + resumeKey + "=$3"
const resumableInstall = `
 SELECT n.id,n.name,n.ip,coalesce(n.domain,''),n.node_port,n.connection_id,n.config_profile_uuid,coalesce(n.country_code,''),a.id,
 coalesce(a.status='online' AND a.last_heartbeat_at>now()-interval '2 minutes',false),
 r.id,r.params::text,s.step_order,` + resumeKey + `,coalesce(t.status,''),s.type
 FROM nodes n JOIN agents a ON a.node_id=n.id AND a.role='node'
 JOIN node_install_recipes r ON r.node_id=n.id AND r.mode='native_ssh' AND r.status='failed'
 JOIN agent_enrollment_tokens e ON e.id=r.id AND e.node_id=n.id AND e.used_by_agent=a.id AND e.project_id=n.project_id
 JOIN node_install_steps s ON s.recipe_id=r.id AND (
   (s.type='remnanode.install' AND s.status='failed') OR
   (s.type='cdn.site' AND (s.status='failed' OR (s.status='success' AND r.params->>'cdn_task_id' IS NOT NULL))))
 LEFT JOIN agent_tasks t ON s.type='remnanode.install' AND t.node_id=n.id AND t.agent_id=a.id AND t.kind='remnanode.install'
 AND t.created_by='axottle-install' AND t.status IN ('failed','canceled') AND t.created_at BETWEEN s.started_at AND s.finished_at
 AND t.payload_json->>'axottle_expected_agent_id'=a.id AND t.payload_json->>'node_port'=n.node_port::text
 WHERE (t.id IS NOT NULL OR (s.type='cdn.site' AND r.params->>'cdn_origin'=n.domain
 AND r.params->>'cdn_address'=n.domain_config_json#>>'{yandex_cdn,address}' AND coalesce(r.params->>'cdn_site','')<>''))
 AND n.project_id=$1 AND n.management_mode='axottle_managed' AND n.status='active' AND n.traffic_status='standby'
 AND n.remnawave_node_id IS NULL AND r.params->>'remnawave_attach_mode'='create_new'
 AND r.params->>'ip'=n.ip AND r.params->>'connection_id'=n.connection_id
 AND r.params->>'node_port'=n.node_port::text AND r.params->>'config_profile_uuid'=n.config_profile_uuid
 AND NOT EXISTS (SELECT 1 FROM node_install_recipes x WHERE x.node_id=n.id AND x.id<>r.id AND (x.status='running' OR x.created_at>=r.created_at))
 AND NOT EXISTS (SELECT 1 FROM node_install_steps x WHERE x.recipe_id=r.id AND
 ((x.step_order<s.step_order AND x.status<>'success') OR (x.step_order>s.step_order AND x.status<>'skipped')))
 AND NOT EXISTS (SELECT 1 FROM agent_tasks x WHERE x.node_id=n.id AND x.kind='remnanode.install'
 AND (t.id IS NULL AND (x.created_at>=r.created_at OR x.status IN ('pending','leased','running')) OR x.id<>t.id AND (x.status IN ('pending','leased','running') OR x.created_at>=t.created_at)))`

type resumeCandidate struct {
	reserveNode
	Step               string `json:"resume_step"`
	CDNSite            string `json:"cdn_site,omitempty"`
	Recipe             string `json:"recipe_id"`
	Task               string `json:"failed_task_id"`
	Site               bool   `json:"publish_inkdown"`
	Primary            bool   `json:"use_primary"`
	Deferred           bool   `json:"deferred_registration"`
	params, taskStatus string
	order              int
}

func (n *resumeCandidate) read(row interface{ Scan(...any) error }) error {
	if err := row.Scan(&n.ID, &n.Name, &n.IP, &n.Domain, &n.Port, &n.Connection, &n.Profile, &n.country, &n.agent, &n.Online, &n.Recipe, &n.params, &n.order, &n.Task, &n.taskStatus, &n.Step); err != nil {
		return err
	}
	var saved struct {
		CDNSite  string `json:"cdn_site"`
		Site     bool   `json:"publish_inkdown"`
		Primary  bool   `json:"use_primary"`
		Deferred bool   `json:"deferred_registration"`
	}
	if err := json.Unmarshal([]byte(n.params), &saved); err != nil {
		return err
	}
	n.CDNSite = saved.CDNSite
	n.Site, n.Primary, n.Deferred = saved.Site, saved.Primary, saved.Deferred
	return nil
}

func (a *APIPlane) resumeCandidates(ctx context.Context, project string) ([]resumeCandidate, error) {
	rows, err := a.db.QueryContext(ctx, resumableInstall+" ORDER BY n.name,n.id", project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []resumeCandidate{}
	for rows.Next() {
		var n resumeCandidate
		if e := n.read(rows); e != nil {
			return nil, e
		}
		list = append(list, n)
	}
	return list, rows.Err()
}

func (a *APIPlane) resumeInstall(w http.ResponseWriter, r *http.Request, op *Operator, project string) {
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	if !op.Can("nodes.edit") {
		fail(403, "Нужно право редактирования нод.")
		return
	}
	var input struct {
		Recipe string `json:"recipe_id"`
		Task   string `json:"failed_task_id"`
	}
	if decodeJSONLimit(r, &input, 1024) != nil || !agentIDPattern.MatchString(input.Recipe) || !agentIDPattern.MatchString(input.Task) {
		fail(400, "Выберите незавершённую установку.")
		return
	}
	const one = resumableInstall + resumeByID
	ctx := r.Context()
	var n resumeCandidate
	if err := n.read(a.db.QueryRowContext(ctx, one, project, input.Recipe, input.Task)); err != nil || !n.Online {
		fail(409, "Нода недоступна, установка уже продолжена или параметры изменились. Обновите список.")
		return
	}
	if (n.Site || n.Step == "cdn.site") && !op.Can("selfsteal.manage") {
		fail(403, "Нужно право управления SelfSteal.")
		return
	}
	select {
	case a.install.slots <- struct{}{}:
	default:
		fail(429, "Уже выполняются другие установки.")
		return
	}
	started := false
	defer func() {
		if !started {
			<-a.install.slots
		}
	}()
	// Do not accept new configuration or authentication material from the browser.
	var q setupRequest
	if json.Unmarshal([]byte(n.params), &q) != nil || n.Deferred != (len(q.Inbounds) == 0) || !agentIDPattern.MatchString(q.Profile) {
		fail(409, "Не удалось проверить сохранённые параметры.")
		return
	}
	q.Name, q.Domain, q.Location = n.Name, n.Domain, map[string]string{"country_code": n.country}
	q.Cert, q.DNS = "none", "manual"
	if n.Site {
		q.Cert = "auto_issue"
	}
	// Primary has already been resolved. Validate the exact saved UUIDs instead
	// of selecting or creating a replacement profile.
	q.Primary = false
	// Validate the resolved Remnawave profile first. The CDN role was
	// provisioned before this step and must never re-run certificate or UFW setup.
	q.CDNSite = ""
	if !q.normalize() || !q.valid() {
		fail(409, "Проверьте параметры ноды в карточке.")
		return
	}
	j := &setupJob{api: a, op: op, q: q, project: project, recipe: n.Recipe, node: n.ID, agent: n.agent, resumeOrder: n.order, resumeStep: n.Step, dns: a.install.dns(ctx, q)}
	if n.Site {
		if !j.dns.Ready {
			fail(409, j.dns.Message)
			return
		}
		j.siteRequest = siteRequest(r, project)
	}
	if err := j.preparePanel(ctx); err != nil {
		fail(422, err.Error())
		return
	}
	if n.Primary {
		in, err := j.inspectPrimary(ctx, n.Profile)
		if err != nil || !n.Deferred && (len(q.Inbounds) != 1 || q.Inbounds[0] != in) {
			fail(409, errManualPrimary.Error())
			return
		}
		j.q.Primary = true
	}
	if n.Step == "cdn.site" {
		var origin struct {
			Domain  string `json:"cdn_origin"`
			Address string `json:"cdn_address"`
		}
		if !n.Primary || n.Deferred || n.Site || !q.UFW || json.Unmarshal([]byte(n.params), &origin) != nil || origin.Domain != n.Domain || origin.Address == "" {
			fail(409, "Привязка CDN изменилась. Проверьте карточку ноды.")
			return
		}
		j.q.CDN, j.q.CDNSite = origin.Address, n.CDNSite
		if _, _, err := j.cdnSiteTarget(ctx); err != nil {
			fail(409, err.Error())
			return
		}
	}
	if n.taskStatus == "canceled" {
		probe, stop := context.WithTimeout(ctx, 22*time.Second)
		result, err := j.task(probe, "service.status", map[string]any{"services": []string{"docker:remnanode"}}, "")
		stop()
		if err != nil || !remnanodeAbsent(result) {
			fail(409, "Агент не подтвердил отсутствие контейнера Remnanode. Проверьте службы ноды перед повторной установкой.")
			return
		}
	}
	if err := j.reopenInstall(ctx, n); err != nil {
		fail(409, "Параметры изменились или установка уже запущена. Обновите список.")
		return
	}
	started = true
	a.recordAudit(ctx, op, "node.install.resume", "node", n.ID, n.Name, "Продолжена установка через агент с этапа "+n.Step, true)
	go func() { defer func() { <-a.install.slots }(); j.run() }()
	writeJSON(w, 202, map[string]string{"id": n.ID, "recipe_id": n.Recipe, "status": "running"})
}

func remnanodeAbsent(result map[string]any) bool {
	services, _ := result["services"].([]any)
	if len(services) != 1 {
		return false
	}
	service, _ := services[0].(map[string]any)
	return service["name"] == "docker:remnanode" && service["state"] == "absent"
}

func (j *setupJob) reopenInstall(ctx context.Context, before resumeCandidate) error {
	tx, err := j.api.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext('axottle.node.setup'))"); err != nil {
		return err
	}
	var now resumeCandidate
	if err = now.read(tx.QueryRowContext(ctx, resumableInstall+resumeByID+" FOR UPDATE OF n,r,s", j.project, before.Recipe, before.Task)); err != nil || now != before {
		return errSetupConflict
	}
	// Keep the original enrollment and successful steps for standby and UFW
	// ownership checks. The old task and its diagnostics stay in the agent log.
	if _, err = tx.ExecContext(ctx, `UPDATE node_install_steps SET status='pending',started_at=NULL,finished_at=NULL,error=NULL
 WHERE recipe_id=$1 AND step_order>=$2 AND (status IN ('failed','skipped')
 OR (step_order=$2 AND type='cdn.site' AND status='success'))`, before.Recipe, before.order); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE node_install_recipes SET status='running',finished_at=NULL,error=NULL,updated_at=now()
 WHERE id=$1 AND status='failed'`, before.Recipe)
	if err != nil || !oneSetupRow(result) {
		return errSetupConflict
	}
	return tx.Commit()
}
