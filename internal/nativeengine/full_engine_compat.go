package nativeengine

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/auth"
	"github.com/looksmm/AxottleV2-engine/runtime/db"
)

// engineOnly leaves the body and headers intact for the paired Engine.
// Standalone panels must not acknowledge an operation they cannot execute.
func (a *APIPlane) engineOnly(w http.ResponseWriter, r *http.Request) bool {
	if a.HasEngine {
		return false
	}
	if _, ok := a.requireOperator(w, r); ok {
		w.Header().Set("X-Axottle-Engine", "native-go")
		writeJSON(w, http.StatusNotImplemented, map[string]any{"ok": false, "error": "Эта операция недоступна во встроенном Engine. Изменения не внесены.", "code": "engine.unsupported_operation"})
	}
	return true
}

func (a *APIPlane) handleFullEngineCompat(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path

	// --- Setup & Auth extras ---
	switch {
	case r.Method == http.MethodPost && p == "/api/v1/auth/change-password":
		a.handleChangePassword(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/auth/providers":
		w.Header().Set("X-Axottle-Engine", "native-go")
		writeJSON(w, http.StatusOK, map[string]any{
			"providers": []map[string]any{
				{"id": "password", "enabled": true},
				{"id": "telegram", "enabled": false},
			},
			"telegram_enabled": false,
		})
		return true
	case strings.HasPrefix(p, "/api/v1/auth/telegram"):
		return a.engineOnly(w, r)
	}

	// --- Projects CRUD ---
	switch {
	case r.Method == http.MethodPost && p == "/api/v1/projects":
		a.handleCreateProject(w, r)
		return true
	case strings.HasPrefix(p, "/api/v1/projects/"):
		id := strings.TrimPrefix(p, "/api/v1/projects/")
		if !strings.Contains(id, "/") && agentIDPattern.MatchString(id) {
			if r.Method == http.MethodPatch {
				a.handleUpdateProject(w, r, id)
				return true
			}
			if r.Method == http.MethodDelete {
				a.handleDeleteProject(w, r, id)
				return true
			}
		}
	}

	// --- Global Search ---
	switch {
	case r.Method == http.MethodGet && p == "/api/v1/search":
		a.handleGlobalSearch(w, r)
		return true
	case r.Method == http.MethodPost && p == "/api/v1/search/hit":
		if a.HasEngine {
			return false
		}
		a.searchHit(w, r)
		return true
	}

	// --- Pool Members CRUD (/api/v1/node-groups/{id}/members...) ---
	if rest, ok := strings.CutPrefix(p, "/api/v1/node-groups/"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) >= 2 && agentIDPattern.MatchString(parts[0]) && parts[1] == "members" {
			gid := parts[0]
			if len(parts) == 2 && r.Method == http.MethodPost {
				a.handleAddPoolMember(w, r, gid)
				return true
			}
			if len(parts) == 3 && agentIDPattern.MatchString(parts[2]) {
				if r.Method == http.MethodPatch || r.Method == http.MethodPut {
					a.handleUpdatePoolMember(w, r, gid, parts[2])
					return true
				}
				if r.Method == http.MethodDelete {
					a.handleDeletePoolMember(w, r, gid, parts[2])
					return true
				}
			}
		}
	}

	// --- Node extras (status-refresh, domains CRUD, selfsteal writes) ---
	if r.Method == http.MethodPost && p == "/api/v1/nodes/status-refresh" {
		op, ok := a.requireOperator(w, r)
		if !ok {
			return true
		}
		pid, allowed := a.requireProject(w, r, op)
		if !allowed {
			return true
		}
		if err := a.refreshAgentFreshness(r.Context(), pid); err != nil {
			storageFailure(w)
			return true
		}
		synced := a.syncRemnawaveNodesSnapshot(r.Context(), pid, true)
		w.Header().Set("X-Axottle-Engine", "native-go")
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"synced_nodes": synced,
			"refreshed_at": time.Now().UTC().Format(time.RFC3339),
		})
		return true
	}
	if rest, ok := strings.CutPrefix(p, "/api/v1/nodes/"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) >= 2 && agentIDPattern.MatchString(parts[0]) {
			nodeID := parts[0]
			switch {
			case len(parts) == 2 && parts[1] == "domains" && r.Method == http.MethodPost:
				a.handleCreateNodeDomain(w, r, nodeID)
				return true
			case len(parts) == 3 && parts[1] == "domains" && agentIDPattern.MatchString(parts[2]) && r.Method == http.MethodDelete:
				a.handleDeleteNodeDomain(w, r, nodeID, parts[2])
				return true
			case len(parts) == 3 && parts[1] == "selfsteal" && parts[2] == "existing" && r.Method == http.MethodPut:
				if a.HasEngine {
					return false
				}
				a.handleExistingSite(w, r, nodeID)
				return true
			case len(parts) == 4 && parts[1] == "selfsteal" && parts[2] == "existing" && parts[3] == "inspect" && r.Method == http.MethodPost:
				if a.HasEngine {
					return false
				}
				a.handleExistingSite(w, r, nodeID)
				return true
			case parts[1] == "censor-check" || parts[1] == "runtime-probe" || parts[1] == "verify" || parts[1] == "scanner-guard" || parts[1] == "selfsteal" || parts[1] == "enroll":
				return a.engineOnly(w, r)
			}
		}
	}

	// --- Health extras (analytics, mute, recovery catalog, external providers) ---
	switch {
	case r.Method == http.MethodGet && p == "/api/v1/health/connection-units/analytics":
		a.handleHealthUnitAnalytics(w, r)
		return true
	case p == "/api/v1/health/incidents/mute" && (r.Method == http.MethodPost || r.Method == http.MethodDelete):
		a.handleMuteIncident(w, r)
		return true
	case r.Method == http.MethodPost && p == "/api/v1/agent/releases/refresh":
		a.handleAgentReleaseLatest(w, r)
		return true
	}

	if rest, ok := strings.CutPrefix(p, "/api/v1/connection-units/"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) >= 2 {
			switch parts[1] {
			case "compile", "compile-plan", "apply", "xray-json":
				return false
			}
		}
		return a.engineOnly(w, r)
	}
	for _, root := range []string{
		"health/recovery/actions/catalog", "health/connection-units", "health/external-providers",
		"agent/update-rollouts", "agent/cloud-init-campaign", "agent/fleet-enrollment", "onboarding",
		"security", "abuse", "performance-profiles", "openflux", "censor-check",
		"decoy", "geo-assets", "integrations/cloudflare", "settings", "security-profiles", "transit-pool-policies",
		"internal-tokens", "mcp", "notifications/telegram", "statuspage",
		"subscription-presentation",
	} {
		path := "/api/v1/" + root
		if p == path || strings.HasPrefix(p, path+"/") {
			return a.engineOnly(w, r)
		}
	}
	return false
}

func (a *APIPlane) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := decodeJSONLimit(r, &req, 16<<10); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid body"})
		return
	}
	if err := auth.ValidatePassword(req.NewPassword); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	token, _ := extractOperatorToken(r)
	service := auth.NewService(&db.DB{DB: a.db}, nil)
	if err := service.ChangePassword(r.Context(), op.ID, req.OldPassword, req.NewPassword, token); err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, auth.ErrWrongPassword) || errors.Is(err, auth.ErrPasswordUnchanged) {
			code = http.StatusBadRequest
		}
		writeJSON(w, code, map[string]string{"error": "password change refused"})
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]string{"status": "password changed"})
}

func (a *APIPlane) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.IsBootstrapSuperuser {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "bootstrap administrator required"})
		return
	}
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := decodeJSONLimit(r, &req, 16<<10); err != nil || strings.TrimSpace(req.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "project name is required"})
		return
	}
	id := "project_" + randomHex(16)
	_, err := a.db.ExecContext(r.Context(), `
		INSERT INTO projects (id, name, description, created_at, updated_at)
		VALUES ($1, $2, $3, now(), now())`, id, strings.TrimSpace(req.Name), req.Description)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "project create failed"})
		return
	}
	a.handleGetProject(w, r, id)
}

func (a *APIPlane) handleUpdateProject(w http.ResponseWriter, r *http.Request, id string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("settings.manage") || !op.CanAccessProject(id) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	var body map[string]any
	if err := decodeJSONLimit(r, &body, 16<<10); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	_, err := a.db.ExecContext(r.Context(), `
		UPDATE projects
		SET name = CASE WHEN $2 <> '' THEN $2 ELSE name END,
		    description = CASE WHEN $3 THEN $4 ELSE description END,
		    updated_at = now()
		WHERE id = $1`, id, strField(body, "name"), hasKey(body, "description"), strField(body, "description"))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "project update failed"})
		return
	}
	a.handleGetProject(w, r, id)
}

func (a *APIPlane) handleDeleteProject(w http.ResponseWriter, r *http.Request, id string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.IsBootstrapSuperuser {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "bootstrap administrator required"})
		return
	}
	if _, err := a.db.ExecContext(r.Context(), `DELETE FROM projects WHERE id = $1`, id); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "project is not empty"})
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (a *APIPlane) handleGlobalSearch(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	like := "%" + strings.ToLower(q) + "%"
	w.Header().Set("Cache-Control", "private, no-store")
	results := make([]map[string]any, 0)
	appendHit := func(id, kind, legacy, name, subtitle, icon, path string) {
		results = append(results, map[string]any{"id": id, "kind": kind, "type": legacy, "title": name, "subtitle": subtitle, "icon": icon, "url": path, "href": path})
	}
	ctx := r.Context()

	if op.Can("nodes.view") {
		if nRows, err := a.db.QueryContext(ctx, `
		SELECT id, name, coalesce(ip,''), coalesce(domain,'')
		FROM nodes WHERE status <> 'removed' AND project_id = $1
		  AND ($2 = '' OR lower(name) LIKE $3 OR lower(coalesce(ip,'')) LIKE $3 OR lower(coalesce(domain,'')) LIKE $3)
		ORDER BY (SELECT hits FROM search_hits h WHERE h.admin_id=$4 AND h.kind='node'
           AND h.entity_id=nodes.id AND h.prefix='') DESC NULLS LAST, name ASC, id ASC LIMIT 10`, pid, q, like, op.ID); err != nil {
			storageFailure(w)
			return
		} else {
			for nRows.Next() {
				var id, name, ip, dom string
				if err := nRows.Scan(&id, &name, &ip, &dom); err != nil {
					nRows.Close()
					storageFailure(w)
					return
				}
				appendHit(id, "node", "node", name, strings.TrimSpace(ip+" "+dom), "Server", "/new/nodes/"+id)
			}
			if err := nRows.Err(); err != nil {
				storageFailure(w)
				return
			}

			_ = nRows.Close()
		}
	}

	if op.Can("connection_units.view") {
		if fRows, err := a.db.QueryContext(ctx, `
		SELECT id, name, coalesce(mode,'standalone')
		FROM connection_bundles WHERE project_id = $1
		  AND ($2 = '' OR lower(name) LIKE $3)
		ORDER BY (SELECT hits FROM search_hits h WHERE h.admin_id=$4 AND h.kind='unit'
           AND h.entity_id=connection_bundles.id AND h.prefix='') DESC NULLS LAST, name ASC, id ASC LIMIT 10`, pid, q, like, op.ID); err != nil {
			storageFailure(w)
			return
		} else {
			for fRows.Next() {
				var id, name, mode string
				if err := fRows.Scan(&id, &name, &mode); err != nil {
					fRows.Close()
					storageFailure(w)
					return
				}
				appendHit(id, "unit", "connection_unit", name, mode, "Workflow", "/new/connection-units/"+id)
			}
			if err := fRows.Err(); err != nil {
				storageFailure(w)
				return
			}

			_ = fRows.Close()
		}
	}

	if op.Can("connection_units.view") {
		if gRows, err := a.db.QueryContext(ctx, `
		SELECT id, name FROM node_groups WHERE project_id = $1
		  AND ($2 = '' OR lower(name) LIKE $3)
		ORDER BY (SELECT hits FROM search_hits h WHERE h.admin_id=$4 AND h.kind='node_group'
           AND h.entity_id=node_groups.id AND h.prefix='') DESC NULLS LAST, name ASC, id ASC LIMIT 10`, pid, q, like, op.ID); err != nil {
			storageFailure(w)
			return
		} else {
			for gRows.Next() {
				var id, name string
				if err := gRows.Scan(&id, &name); err != nil {
					gRows.Close()
					storageFailure(w)
					return
				}
				appendHit(id, "node_group", "node_group", name, "Транзитный пул", "Layers", "/new/connection-units/"+id+"?kind=transit_pool")
			}
			if err := gRows.Err(); err != nil {
				storageFailure(w)
				return
			}

			_ = gRows.Close()
		}
	}

	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"results": results, "items": results})
}

func (a *APIPlane) handleAddPoolMember(w http.ResponseWriter, r *http.Request, gid string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.edit") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	var req struct {
		NodeID   string `json:"node_id"`
		Enabled  *bool  `json:"enabled"`
		Drained  bool   `json:"drained"`
		Priority int    `json:"priority"`
		Weight   int    `json:"weight"`
	}
	if err := decodeJSONLimit(r, &req, 16<<10); err != nil || !agentIDPattern.MatchString(req.NodeID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid node_id required"})
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	weight := req.Weight
	if weight <= 0 {
		weight = 100
	}
	a.mutatePoolMember(w, r, op, gid, req.NodeID, "add", enabled, req.Drained, req.Priority, weight)
}

func (a *APIPlane) handleUpdatePoolMember(w http.ResponseWriter, r *http.Request, gid, nodeID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.edit") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	var req struct {
		Enabled  *bool `json:"enabled"`
		Drained  *bool `json:"drained"`
		Priority *int  `json:"priority"`
		Weight   *int  `json:"weight"`
	}
	if err := decodeJSONLimit(r, &req, 16<<10); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	a.mutatePoolMember(w, r, op, gid, nodeID, "update", req.Enabled, req.Drained, req.Priority, req.Weight)
}

func (a *APIPlane) handleDeletePoolMember(w http.ResponseWriter, r *http.Request, gid, nodeID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.edit") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	a.mutatePoolMember(w, r, op, gid, nodeID, "delete")
}

func (a *APIPlane) handleCreateNodeDomain(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.operate") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	if _, code := a.verifyNodeAccess(r.Context(), op, r, nodeID); code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	var req struct {
		Domain   string `json:"domain"`
		DNSMode  string `json:"dns_mode"`
		CertMode string `json:"cert_mode"`
	}
	if err := decodeJSONLimit(r, &req, 16<<10); err != nil || strings.TrimSpace(req.Domain) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "domain is required"})
		return
	}
	req.Domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(req.Domain), "."))
	if len(req.Domain) > 253 || !installHost.MatchString(req.Domain) || strings.HasSuffix(req.Domain, ".local") || strings.HasSuffix(req.Domain, ".internal") {
		writeJSON(w, 400, map[string]string{"error": "Укажите доменное имя без протокола и пути."})
		return
	}
	tx := a.domainEdit(w, r, nodeID)
	if tx == nil {
		return
	}
	defer tx.Rollback()
	id := "nd_" + randomHex(12)
	_, err := tx.ExecContext(r.Context(), `
		INSERT INTO node_domains (id, node_id, domain, managed, dns_mode, cert_mode, created_at, updated_at)
		VALUES ($1, $2, $3, true, $4, $5, now(), now())`,
		id, nodeID, strings.TrimSpace(req.Domain), req.DNSMode, req.CertMode,
	)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "domain already exists"})
		return
	}
	if tx.Commit() != nil {
		writeJSON(w, 500, map[string]string{"error": "domain write failed"})
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "node_id": nodeID, "domain": req.Domain})
}

func (a *APIPlane) handleDeleteNodeDomain(w http.ResponseWriter, r *http.Request, nodeID, domID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.operate") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	if _, code := a.verifyNodeAccess(r.Context(), op, r, nodeID); code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	tx := a.domainEdit(w, r, nodeID)
	if tx == nil {
		return
	}
	defer tx.Rollback()
	var primary bool
	if tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT FROM nodes n JOIN node_domains d ON n.id=d.node_id AND lower(n.domain)=d.domain WHERE n.id=$1 AND d.id=$2)`, nodeID, domID).Scan(&primary) != nil {
		writeJSON(w, 500, map[string]string{"error": "domain lookup failed"})
		return
	}
	if primary {
		var used bool
		if tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT FROM node_config_contributions WHERE node_id=$1 AND status='active')`, nodeID).Scan(&used) != nil || used {
			writeJSON(w, 409, map[string]string{"error": errDomainBusy.Error()})
			return
		}
	}
	result, err := tx.ExecContext(r.Context(), `DELETE FROM node_domains WHERE id = $1 AND node_id = $2`, domID, nodeID)
	if !changedRow(w, result, err) {
		return
	}
	if tx.Commit() != nil {
		writeJSON(w, 500, map[string]string{"error": "domain write failed"})
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": domID})
}

func (a *APIPlane) handleMuteIncident(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireAny(w, r, "health.manage")
	if !ok {
		return
	}
	var req struct {
		NodeID     string `json:"node_id"`
		ProblemKey string `json:"problem_key"`
	}
	if err := decodeJSONLimit(r, &req, 8<<10); err != nil || req.NodeID == "" || req.ProblemKey == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "node_id and problem_key required"})
		return
	}
	if _, code := a.verifyNodeAccess(r.Context(), op, r, req.NodeID); code != 200 {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	var err error
	if r.Method == http.MethodDelete {
		_, err = a.db.ExecContext(r.Context(), `DELETE FROM health_incident_mutes WHERE node_id = $1 AND problem_key = $2`, req.NodeID, req.ProblemKey)
	} else {
		_, err = a.db.ExecContext(r.Context(), `
			INSERT INTO health_incident_mutes (node_id, problem_key, created_by, created_at)
			VALUES ($1, $2, $3, now()) ON CONFLICT (node_id, problem_key) DO NOTHING`,
			req.NodeID, req.ProblemKey, op.Username,
		)
	}
	if err != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

var _ = errors.Is
