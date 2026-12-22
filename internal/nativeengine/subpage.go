package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2/internal/franchise"
	"github.com/looksmm/AxottleV2/internal/remnapage"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

type subpageConnection struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type pageChange struct {
	Revision string            `json:"revision"`
	Settings *subpage.Settings `json:"settings"`
}

func (a *APIPlane) pageConnections(ctx context.Context, pid string) ([]subpageConnection, error) {
	rows, err := a.db.QueryContext(ctx, "SELECT id,name FROM remnawave_connections WHERE project_id=$1 ORDER BY name,id", pid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []subpageConnection{}
	for rows.Next() {
		var c subpageConnection
		if err := rows.Scan(&c.ID, &c.Name); err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}
func (a *APIPlane) handleSubscriptionPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	pid := r.Header.Get("X-Axottle-Project")
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	deploy := op.Can("subscription_page.deploy") && op.Can("remnawave.manage")
	if pid == "" || !op.allowsResource(r, pid) || !op.Can("subscription_page.view") || r.Method != "GET" && !deploy {
		fail(403, "Недостаточно прав для этой операции в выбранном проекте.")
		return
	}
	if r.Method != "GET" && r.Method != "PUT" {
		w.Header().Set("Allow", "GET, PUT")
		fail(405, "Неверный метод.")
		return
	}
	cid, id := r.URL.Query().Get("connection_id"), r.URL.Query().Get("page_id")
	ctx := r.Context()
	out := map[string]any{"project_id": pid, "deploy": deploy}
	if cid == "" && id == "" && r.Method == "GET" {
		list, err := a.pageConnections(ctx, pid)
		if err != nil {
			fail(503, "Не удалось получить подключения проекта.")
			return
		}
		out["connections"] = list
		if canSetupDelivery(op) && a.Secrets != nil && a.agents != nil {
			out["pool"] = true
			nodes, err := a.deliveryNodes(ctx, pid)
			if err != nil {
				storageFailure(w)
				return
			}
			if len(nodes) > 0 {
				out["sub_nodes"] = nodes
			}
		}
		if op.IsBootstrapSuperuser {
			if cfg, err := subpage.ConfiguredServer(); err == nil && cfg != nil && cfg.Project == pid {
				out["agent_connection_id"] = cfg.Connection
			}
		}
		writeJSON(w, 200, out)
		return
	}
	if cid == "" || id == "" && r.Method != "GET" {
		fail(400, "Выберите подключение и страницу.")
		return
	}
	if a.Secrets == nil {
		fail(503, "Хранилище подключений недоступно.")
		return
	}
	found, base, token, err := a.resolveRemnawaveConn(ctx, pid, cid)
	if err != nil || found != cid {
		if errors.Is(err, sql.ErrNoRows) {
			fail(404, "Подключение не найдено в проекте.")
			return
		}
		fail(503, "Проверьте подключение Remnawave.")
		return
	}
	c := remnapage.Client{Base: base, Token: token}
	out["connection_id"] = cid
	if id == "" {
		pages, err := c.List(ctx)
		if err != nil {
			fail(502, err.Error())
			return
		}
		out["pages"] = pages
		writeJSON(w, 200, out)
		return
	}
	var input pageChange
	if r.Method == "PUT" {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || input.Revision == "" || input.Settings == nil {
			fail(400, "Не переданы параметры страницы или версия.")
			return
		}
		// Serialize editor writes against the same panel, including simultaneous
		// edits by two operators that start with the same revision.
		key := remnapage.Hash([]string{base, id})
		lock := &a.pageWrites[key[0]%byte(len(a.pageWrites))]
		lock.Lock()
		defer lock.Unlock()
	}
	p, err := c.Get(ctx, id)
	if err != nil {
		fail(502, err.Error())
		return
	}
	version := func() string { return remnapage.Hash([]any{pid, cid, base, p}) }
	if r.Method == "PUT" {
		if input.Revision != version() {
			fail(409, remnapage.ErrConflict.Error())
			return
		}
		next, err := subpage.Merge(p.Config, *input.Settings)
		if err != nil {
			fail(400, err.Error())
			return
		}
		p, err = c.Update(ctx, id, remnapage.Hash(p.Config), next)
		if errors.Is(err, remnapage.ErrConflict) {
			fail(409, err.Error())
			return
		}
		if err != nil {
			fail(502, err.Error())
			return
		}
	}
	settings, err := subpage.Read(p.Config)
	if err != nil {
		fail(422, err.Error())
		return
	}
	out["revision"], out["page_id"], out["name"], out["settings"] = version(), id, p.Name, settings
	writeJSON(w, 200, out)
}

type pageWriteLocks [16]sync.Mutex

var serverChange sync.Mutex

func (a *APIPlane) subscriptionServer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	pid, cid := r.Header.Get("X-Axottle-Project"), r.URL.Query().Get("connection_id")
	manage := op.Can("subscription_page.deploy") && op.Can("remnawave.manage") && op.Can("nodes.operate") && op.Can("settings.manage")
	if pid == "" || !op.allowsResource(r, pid) || !op.Can("subscription_page.view") || r.Method != "GET" && !manage {
		fail(403, "Недостаточно прав для управления сервером выдачи.")
		return
	}
	if r.Method != "GET" && r.Method != "POST" {
		w.Header().Set("Allow", "GET, POST")
		fail(405, "Неверный метод.")
		return
	}
	var exists bool
	if cid == "" || a.db.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT FROM remnawave_connections WHERE project_id=$1 AND id=$2)", pid, cid).Scan(&exists) != nil || !exists {
		fail(404, "Подключение проекта не найдено.")
		return
	}
	cfg, err := subpage.LoadServer(pid, cid)
	if err != nil {
		fail(503, err.Error())
		return
	}
	view, partner := r.URL.Query().Get("view"), r.URL.Query().Get("partner")
	if view == "pool" {
		if !canSetupDelivery(op) || a.Secrets == nil || a.agents == nil || r.URL.Query().Has("node_id") || r.URL.Query().Has("partner") {
			fail(403, "Управлять пулом может владелец панели.")
			return
		}
		a.deliveryPool(w, r, op, pid, cid, cfg)
		return
	}
	if view == "adopt" || view == "verify" {
		a.adoptSubscription(w, r, op, cfg)
		return
	}
	if view == "setup" || r.URL.Query().Has("node_id") {
		if !canSetupDelivery(op) || r.URL.Query().Has("partner") {
			fail(403, "Устанавливать сервер подписок может владелец панели.")
			return
		}
		if view == "setup" {
			if r.Method != "GET" || r.URL.Query().Has("node_id") {
				fail(400, "Неверные параметры проверки.")
				return
			}
			a.setupDeliveryOverview(w, r, pid, cid, cfg)
			return
		}
		if (view != "" && view != "binding") || a.Secrets == nil || a.agents == nil {
			fail(409, "Подготовка SUB недоступна.")
			return
		}
		cfg, err = setupDeliveryServer(r.Context(), a.db, pid, cid, r.URL.Query().Get("node_id"))
		if err != nil {
			fail(409, "Проверьте ноду SUB и подключение Remnawave.")
			return
		}
	}
	canBind := op.IsBootstrapSuperuser && manage && cfg != nil && !cfg.CheckOnly && cfg.TargetNodeID == "" && a.Secrets != nil && a.agents != nil
	if view == "binding" {
		if !op.IsBootstrapSuperuser || !manage || r.URL.Query().Has("partner") {
			fail(403, "Привязкой агента управляет владелец панели.")
			return
		}
		a.editDeliveryBinding(w, r, op, cfg)
		return
	}
	bindingError := false
	// Serialize changes to the DNS controller and the binding across Core
	// instances. Agent polls use their own transactions and never take this lock.
	if view == "" && cfg != nil && !cfg.CheckOnly {
		if r.Method == "POST" {
			if !serverChange.TryLock() {
				fail(409, "Уже выполняется изменение сервера выдачи.")
				return
			}
			defer serverChange.Unlock()
			guard, err := a.db.BeginTx(r.Context(), nil)
			if err != nil {
				storageFailure(w)
				return
			}
			defer guard.Rollback()
			if _, err := lockDelivery(r.Context(), guard, bindingKey(cfg)); err != nil {
				fail(409, "Уже выполняется изменение сервера выдачи.")
				return
			}
		}
		effective, err := effectiveServer(r.Context(), a.db, cfg)
		if err == nil {
			cfg = effective
		} else if canBind && r.Method == "GET" && errors.Is(err, subpage.ErrChanged) {
			// The owner still needs the detached editor to clear a stale binding.
			bindingError = true
		} else {
			fail(409, "Проверьте привязку ноды в настройках Core.")
			return
		}
	}
	if cfg != nil && cfg.TargetNodeID != "" && !op.IsBootstrapSuperuser {
		manage = false
		if r.Method == "POST" {
			fail(403, "Управлять ролью сервера выдачи может владелец панели.")
			return
		}
	}
	canInspect := op.Can("remnawave.manage")
	canPartners := canInspect && op.Can("subscribers.manage") && op.Can("nodes.operate") && op.Can("settings.manage")
	if view == "agent" || view == "probe" {
		if !canPartners || !op.IsBootstrapSuperuser || !manage || r.URL.Query().Has("partner") {
			fail(403, "Управление агентом доступно владельцу панели.")
			return
		}
		if cfg == nil || a.Secrets == nil || a.FranchisesUnavailable() {
			fail(503, "Проверьте подключение сервера выдачи и доступность франшиз.")
			return
		}
		if view == "probe" {
			if r.Method != "POST" {
				w.Header().Set("Allow", "POST")
				fail(405, "Неверный метод.")
				return
			}
			if cfg.CheckOnly {
				fail(403, "Доступен только просмотр.")
				return
			}
			a.editDeliveryProbe(w, r, op, *cfg)
			return
		}
		a.deliveryControl(w, r, op, *cfg)
		return
	}
	result := map[string]any{"project_id": pid, "connection_id": cid, "manage": manage && cfg != nil && !cfg.CheckOnly, "server": nil, "can_inspect": canInspect}
	if cfg != nil {
		result["delivery"] = map[string]any{"domain": cfg.Domain, "prefix": cfg.Prefix, "check_only": cfg.CheckOnly}
		if cfg.SetupNode != "" {
			result["setup_node"] = cfg.SetupNode
			result["can_inspect"] = false
			canPartners = false
		}
	}
	if canBind && view == "" {
		result["can_bind"] = true
	}
	if view != "" && (view != "inspect" || r.Method != "GET") || partner != "" && view != "inspect" {
		fail(400, "Неверные параметры проверки.")
		return
	}
	if view == "inspect" && (!canInspect || partner != "" && !canPartners) {
		fail(403, "Недостаточно прав для проверки выдачи.")
		return
	}
	var selected franchise.DeliveryDomain
	if canPartners && (view == "" || partner != "") {
		var domains []franchise.DeliveryDomain
		if !a.FranchisesUnavailable() {
			domains, err = a.franchises().DeliveryDomains(r.Context(), pid, cid, partner)
		}
		if domains == nil || err != nil {
			if partner != "" {
				fail(503, "Не удалось сверить опубликованный домен.")
				return
			}
			result["partners_unavailable"] = true
		} else {
			result["partners"] = domains
			if partner != "" && len(domains) == 1 {
				selected = domains[0]
			}
		}
	}
	if view == "inspect" {
		if selected.ID != partner {
			fail(409, "Привязка домена изменилась.")
			return
		}
		if a.Secrets == nil {
			fail(503, "Хранилище подключений недоступно.")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
		defer cancel()
		found, base, token, revision, e := a.remnaSnapshot(ctx, pid, cid)
		if e != nil || found != cid {
			fail(503, "Проверьте подключение Remnawave.")
			return
		}
		if cfg == nil {
			cfg = &subpage.Server{}
		}
		var gateway *bool
		if partner != "" {
			ok := a.franchises().CheckGateway(ctx, selected)
			gateway = &ok
		}
		target, err := currentProbe(ctx, a.db, *cfg, base, selected)
		if err != nil {
			storageFailure(w)
			return
		}
		var assigned *subpage.ProbeAssignment
		if op.Can("subscribers.manage") {
			assigned, err = a.probeAccount(ctx, *cfg, target)
			if err != nil {
				storageFailure(w)
				return
			}
		}
		stillCurrent := func() bool { return a.probeCurrent(ctx, pid, cid, revision, *cfg, target) }
		report := cfg.InspectWithProbe(ctx, remnapage.Client{Base: base, Token: token}, selected.Domain, selected.Squad, selected.Page, gateway, op.Can("subscribers.manage"), assigned, stillCurrent)
		current, ok := a.requireOperator(w, r)
		if !ok {
			return
		}
		if current.ID != op.ID || !current.allowsResource(r, pid) || !current.Can("subscription_page.view") || !current.Can("remnawave.manage") ||
			op.Can("subscribers.manage") && !current.Can("subscribers.manage") || partner != "" && (!current.Can("nodes.operate") || !current.Can("settings.manage")) {
			fail(403, "Доступ к проверке изменился.")
			return
		}
		if !stillCurrent() {
			fail(409, "Настройки проверки изменились. Повторите проверку.")
			return
		}
		writeJSON(w, 200, map[string]any{"project_id": pid, "connection_id": cid, "partner": partner, "inspection": report})
		return
	}
	if cfg != nil && (cfg.PanelBinding || bindingError) {
		result["binding_error"] = bindingError
		if r.Method != "GET" {
			fail(409, "Сначала привяжите агент.")
			return
		}
		result["manage"] = false
		writeJSON(w, 200, result)
		return
	}
	if cfg == nil || cfg.CheckOnly {
		if r.Method != "GET" {
			if cfg != nil {
				fail(403, "Доступна только проверка выдачи.")
				return
			}
			fail(404, "Сервер выдачи не настроен.")
			return
		}
		writeJSON(w, 200, result)
		return
	}
	var in struct{ Action, Revision, Domain string }
	if r.Method == "POST" {
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF || in.Revision == "" || in.Domain != cfg.Domain {
			fail(400, "Проверьте домен и версию настроек.")
			return
		}
		switch in.Action {
		case "install", "update", "move", "rollback":
		default:
			fail(400, "Неизвестное действие.")
			return
		}
	} else {
		in.Action = "check"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 130*time.Second)
	defer cancel()
	var report subpage.Report
	var controllerRead uint64
	if view == "" && cfg.SetupNode == "" && !r.URL.Query().Has("node_id") {
		controllerRead = a.delivery.pool.beginController()
	}
	if cfg.TargetNodeID != "" {
		if in.Action == "update" {
			fail(409, "Обновление установленного комплекта через агента пока недоступно.")
			return
		}
		// Enrolling a replacement host reuses the agent ID. A confirmation
		// obtained before that change must not authorize the new registration.
		if cfg.BoundPanelURL == "" {
			if err := a.db.QueryRowContext(ctx, `SELECT coalesce((SELECT extract(epoch from a.enrolled_at)::text FROM agents a
   JOIN nodes n ON n.id=a.node_id WHERE n.project_id=$1 AND n.id=$2 AND a.id=$3),'missing')`,
				pid, cfg.TargetNodeID, cfg.TargetAgentID).Scan(&cfg.TargetEnrollment); err != nil {
				storageFailure(w)
				return
			}
		}
		report, err = cfg.RunWithAgent(ctx, in.Action, in.Revision, in.Domain, func(ctx context.Context, action string) (subpage.AgentStatus, subpage.TargetState, error) {
			agent, state, err := a.runRoleTask(ctx, r, op.ID, cfg, action)
			if err == nil && in.Action == "move" && agent.State == "ready" {
				err = a.confirmDeliveryMove(ctx, r, op.ID, cfg)
			}
			return agent, state, err
		})
	} else {
		report, err = cfg.Run(ctx, in.Action, in.Revision, in.Domain)
	}
	if r.Method == "POST" {
		audit, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer done()
		event, success := deliveryAudit(in.Action, report, err)
		a.recordAudit(audit, op, event, "remnawave_connection", cid, cfg.Domain, "Сервер выдачи "+cfg.Target, success)
	}
	if canBind && cfg.SetupNode == "" && r.Method == "GET" && errors.Is(err, subpage.ErrDNS) {
		result["manage"] = false
		result["binding_error"] = true
		writeJSON(w, 200, result)
		return
	}
	if err != nil {
		status := 502
		if report.Agent != nil && report.Agent.State == "busy" {
			fail(409, "Установка уже выполняется. Проверьте состояние сервера выдачи.")
			return
		}
		if errors.Is(err, subpage.ErrInventory) {
			status = http.StatusUnprocessableEntity
		} else if errors.Is(err, subpage.ErrChanged) || errors.Is(err, subpage.ErrNotReady) {
			status = 409
		}
		fail(status, err.Error())
		return
	}
	result["server"] = report
	if view == "" && r.Method == http.MethodGet && !r.URL.Query().Has("node_id") && canSetupSubscription(op) && canAdoptServer(cfg) && report.Current == cfg.Target {
		link := a.adoptionView(ctx, cfg, report)
		result["adoption"] = link
		a.delivery.pool.confirmController(controllerRead, cfg, report, link)
	}
	writeJSON(w, 200, result)
}

// A DNS change is confirmed by the controller's read-back. If a health sample
// expires during the change the next check is due, but the switch did succeed.
func deliveryAudit(action string, report subpage.Report, err error) (string, bool) {
	event := "subscription_server." + action
	if err != nil {
		return event, false
	}
	switch action {
	case "move", "rollback":
		return event, true
	case "install":
		if report.Installation == "running" {
			return "subscription_server.install_started", true
		}
	}
	return event, report.Ready
}
