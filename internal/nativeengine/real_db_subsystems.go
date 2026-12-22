package nativeengine

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"
)

// handleRealDBSubsystems serves real Postgres-backed data and mutations for
// security profiles, detectors, egress guard, Cloudflare & Telegram integrations,
// anti-abuse policy/incidents/signals/identities, agent update
// rollouts and persisted health settings.
func (a *APIPlane) handleRealDBSubsystems(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	switch {
	// --- Security Profiles (real 3 rows in security_profiles) ---
	case p == "/api/v1/security-profiles":
		if r.Method == http.MethodGet {
			a.handleListSecurityProfiles(w, r)
			return true
		}
		if r.Method == http.MethodPost {
			a.handleCreateSecurityProfile(w, r)
			return true
		}
	case strings.HasPrefix(p, "/api/v1/security-profiles/"):
		id := strings.TrimPrefix(p, "/api/v1/security-profiles/")
		if !strings.Contains(id, "/") && agentIDPattern.MatchString(id) {
			if r.Method == http.MethodPatch || r.Method == http.MethodPut {
				a.handleUpdateSecurityProfile(w, r, id)
				return true
			}
			if r.Method == http.MethodDelete {
				a.handleDeleteSecurityProfile(w, r, id)
				return true
			}
		}

	// --- Security Detectors & Egress (real 162 + 28 rows) ---
	case r.Method == http.MethodGet && p == "/api/v1/security/detectors/status":
		a.handleListSecurityDetectors(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/security/egress/status":
		a.handleListSecurityEgressStatus(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/security/dangerous-ports/catalog":
		a.handleDangerousPortsCatalog(w, r)
		return true

	// --- Cloudflare Integrations (real 4 verified zones in integrations table) ---
	case p == "/api/v1/integrations/cloudflare":
		if r.Method == http.MethodGet {
			a.handleListCloudflareIntegrations(w, r)
			return true
		}
		if r.Method == http.MethodPost {
			a.handleCreateCloudflareIntegration(w, r)
			return true
		}
	case strings.HasPrefix(p, "/api/v1/integrations/cloudflare/"):
		rest := strings.TrimPrefix(p, "/api/v1/integrations/cloudflare/")
		parts := strings.Split(rest, "/")
		if len(parts) == 1 && agentIDPattern.MatchString(parts[0]) && r.Method == http.MethodDelete {
			a.handleDeleteCloudflareIntegration(w, r, parts[0])
			return true
		}

	// --- Persisted Health Settings (system_settings key='health.settings') ---
	case p == "/api/v1/health/settings/runtime" && r.Method == http.MethodGet:
		a.handleHealthRuntime(w, r)
		return true
	case p == "/api/v1/health/settings":
		if r.Method == http.MethodGet {
			a.handleGetHealthSettings(w, r)
			return true
		}
		if r.Method == http.MethodPatch || r.Method == http.MethodPut {
			a.handleUpdateHealthSettings(w, r)
			return true
		}

	// --- Anti-Abuse (real abuse_policy, abuse_incidents, abuse_signals, service_identities) ---
	case p == "/api/v1/abuse/runtime" && r.Method == http.MethodGet:
		a.handleAbuseRuntime(w, r)
		return true
	case p == "/api/v1/abuse/policy":
		if r.Method == http.MethodGet {
			a.handleGetAbusePolicy(w, r)
			return true
		}
		if r.Method == http.MethodPut || r.Method == http.MethodPatch {
			a.handleUpdateAbusePolicy(w, r)
			return true
		}
	case r.Method == http.MethodGet && p == "/api/v1/abuse/incidents":
		a.handleListAbuseIncidents(w, r)
		return true
	case strings.HasPrefix(p, "/api/v1/abuse/incidents/"):
		rest := strings.TrimPrefix(p, "/api/v1/abuse/incidents/")
		parts := strings.Split(rest, "/")
		if len(parts) >= 1 && agentIDPattern.MatchString(parts[0]) {
			if len(parts) == 1 && r.Method == http.MethodGet {
				a.handleGetAbuseIncident(w, r, parts[0])
				return true
			}
			if (len(parts) == 1 && (r.Method == http.MethodPatch || r.Method == http.MethodPut)) ||
				(len(parts) == 2 && r.Method == http.MethodPost && (parts[1] == "close" || parts[1] == "dismiss" || parts[1] == "resolve")) {
				a.handleCloseAbuseIncident(w, r, parts[0])
				return true
			}
		}
	case r.Method == http.MethodGet && p == "/api/v1/abuse/signals":
		a.handleListAbuseSignals(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/abuse/service-identities":
		a.handleListServiceIdentities(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/abuse/summary":
		a.handleAbuseSummary(w, r)
		return true

	// Fork rollouts use the signed node schedule, separately from Engine jobs.
	case r.Method == http.MethodPost && p == "/api/v1/agent/update-rollouts":
		a.createRollout(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/agent/update-rollouts":
		a.handleListAgentRollouts(w, r)
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/api/v1/agent/update-rollouts/"):
		rid := strings.TrimPrefix(p, "/api/v1/agent/update-rollouts/")
		if !strings.Contains(rid, "/") && agentIDPattern.MatchString(rid) {
			a.handleGetAgentRollout(w, r, rid)
			return true
		}
	}
	return false
}

func (a *APIPlane) handleListSecurityProfiles(w http.ResponseWriter, r *http.Request) {
	op, pid, ok := a.securityProject(w, r, false)
	if !ok {
		return
	}

	rows, err := a.db.QueryContext(r.Context(), `
		SELECT id, name, coalesce(description,''), is_default, coalesce(builtin_key,''), coalesce(modules_json::text,'{}'), created_at, updated_at
		FROM security_profiles
		WHERE project_id=$1 OR builtin_key IS NOT NULL OR (project_id IS NULL AND $2)
		ORDER BY is_default DESC, name ASC`, pid, op.IsAdmin)
	list := make([]map[string]any, 0)
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, name, desc, bkey, modRaw string
		var isDef bool
		var cr, up time.Time
		if rows.Scan(&id, &name, &desc, &isDef, &bkey, &modRaw, &cr, &up) == nil {
			mods := map[string]any{}
			if json.Unmarshal([]byte(modRaw), &mods) != nil {
				storageFailure(w)
				return
			}
			list = append(list, map[string]any{
				"id": id, "name": name, "description": desc, "is_default": isDef,
				"builtin_key": bkey, "modules": mods, "created_at": cr, "updated_at": up,
			})
		} else {
			storageFailure(w)
			return
		}
	}
	if rows.Err() != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"profiles": list, "items": list, "count": len(list)})
}

func (a *APIPlane) handleCreateSecurityProfile(w http.ResponseWriter, r *http.Request) {
	op, pid, ok := a.securityProject(w, r, false)
	if !ok {
		return
	}
	if !op.Can("security.manage") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}

	var req struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Modules     map[string]any `json:"modules"`
	}
	if err := decodeJSONLimit(r, &req, 64<<10); err != nil || strings.TrimSpace(req.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	id := randomHex(8)
	modBytes, _ := json.Marshal(req.Modules)
	if len(modBytes) == 0 || string(modBytes) == "null" {
		modBytes = []byte("{}")
	}
	_, err := a.db.ExecContext(r.Context(), `
		INSERT INTO security_profiles (id, name, description, is_default, modules_json, project_id, created_at, updated_at)
		VALUES ($1, $2, $3, false, $4::jsonb, NULLIF($5,''), now(), now())`,
		id, strings.TrimSpace(req.Name), req.Description, string(modBytes), pid)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "create profile failed"})
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": strings.TrimSpace(req.Name), "description": req.Description, "modules": req.Modules})
}

func (a *APIPlane) handleUpdateSecurityProfile(w http.ResponseWriter, r *http.Request, id string) {
	op, pid, ok := a.securityProject(w, r, false)
	if !ok {
		return
	}
	if !op.Can("security.manage") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	var body map[string]any
	if err := decodeJSONLimit(r, &body, 64<<10); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	var modRaw string
	if m, ok := body["modules"].(map[string]any); ok {
		b, _ := json.Marshal(m)
		modRaw = string(b)
	}
	result, err := a.db.ExecContext(r.Context(), `
		UPDATE security_profiles
		SET name = CASE WHEN $2 <> '' THEN $2 ELSE name END,
		    description = CASE WHEN $3 THEN $4 ELSE description END,
		    modules_json = CASE WHEN $5 <> '' THEN $5::jsonb ELSE modules_json END,
		    updated_at = now()
		WHERE id = $1 AND builtin_key IS NULL AND NOT is_default AND (project_id=$6 OR (project_id IS NULL AND $7))`, id, strField(body, "name"), hasKey(body, "description"), strField(body, "description"), modRaw, pid, op.IsAdmin)
	if !changedRow(w, result, err) {
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (a *APIPlane) handleDeleteSecurityProfile(w http.ResponseWriter, r *http.Request, id string) {
	op, pid, ok := a.securityProject(w, r, false)
	if !ok {
		return
	}
	if !op.Can("security.manage") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	var protected bool
	err := a.db.QueryRowContext(r.Context(), `WITH target AS (SELECT (is_default OR builtin_key IS NOT NULL) AS protected FROM security_profiles WHERE id=$1 AND (project_id=$2 OR (project_id IS NULL AND $3)) FOR UPDATE),
 removed AS (DELETE FROM security_profiles WHERE id=$1 AND NOT (SELECT protected FROM target) RETURNING 1)
 SELECT protected FROM target WHERE protected OR EXISTS(SELECT 1 FROM removed)`, id, pid, op.IsAdmin).Scan(&protected)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "resource not found"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	if protected {
		writeJSON(w, 409, map[string]string{"error": "default profile is protected"})
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (a *APIPlane) handleListSecurityDetectors(w http.ResponseWriter, r *http.Request) {
	_, pid, ok := a.securityProject(w, r, false)
	if !ok {
		return
	}
	nodeID := strings.TrimSpace(r.URL.Query().Get("node_id"))
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT d.node_id, coalesce(n.name,''), d.detector_id, coalesce(d.status,'unknown'), coalesce(d.reason,''),
		       coalesce(d.required_capabilities::text,'[]'), coalesce(d.present_capabilities::text,'[]'),
		       d.last_sample_at, coalesce(d.last_error,''), d.updated_at
		FROM security_detector_status d
		JOIN nodes n ON n.id = d.node_id AND n.project_id=$2 AND n.status<>'removed'
		WHERE ($1 = '' OR d.node_id = $1)
		ORDER BY n.name ASC, d.detector_id ASC LIMIT 300`, nodeID, pid)
	list := make([]map[string]any, 0)
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var nid, nname, detID, st, reason, reqRaw, presRaw, lastErr string
		var sampleAt sql.NullTime
		var up time.Time
		if rows.Scan(&nid, &nname, &detID, &st, &reason, &reqRaw, &presRaw, &sampleAt, &lastErr, &up) == nil {
			reqC := []any{}
			presC := []any{}
			_ = json.Unmarshal([]byte(reqRaw), &reqC)
			_ = json.Unmarshal([]byte(presRaw), &presC)
			item := map[string]any{
				"node_id": nid, "node_name": nname, "detector_id": detID, "status": st,
				"reason": reason, "required_capabilities": reqC, "present_capabilities": presC,
				"last_error": lastErr, "updated_at": up,
			}
			if sampleAt.Valid {
				item["last_sample_at"] = sampleAt.Time
			}
			if !sampleAt.Valid || time.Since(sampleAt.Time) > 5*time.Minute || time.Until(sampleAt.Time) > time.Minute {
				item["status"] = "stale"
			}
			list = append(list, item)
		} else {
			storageFailure(w)
			return
		}
	}
	if rows.Err() != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"detectors": list, "items": list, "count": len(list)})
}

func (a *APIPlane) handleListSecurityEgressStatus(w http.ResponseWriter, r *http.Request) {
	_, pid, ok := a.securityProject(w, r, false)
	if !ok {
		return
	}
	cfg, err := readSchedule(r.Context(), a.db, pid)
	if err != nil {
		storageFailure(w)
		return
	}
	rows, err := securitySnapshot(r.Context(), a.db, pid, r.URL.Query().Get("node_id"), cfg.Minutes, false)
	if err != nil {
		storageFailure(w)
		return
	}
	list := make([]map[string]any, 0, len(rows))
	for _, n := range rows {
		list = append(list, n.guardStatus())
	}
	writeJSON(w, 200, map[string]any{"items": list, "nodes": list, "count": len(list)})
}
func (n securityNode) guardStatus() map[string]any {
	return map[string]any{"node_id": n.ID, "node_name": n.Name, "protection": "egress_guard", "capability": n.firewall, "configured": len(n.Rules) > 0, "live": n.Egress == "applied", "status": n.Egress, "checked_at": n.EgressAt, "measured_at": n.EgressMeasuredAt, "details": map[string]any{"expected_rules": n.Rules}}
}

func (a *APIPlane) handleDangerousPortsCatalog(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := a.securityProject(w, r, false); !ok {
		return
	}
	ports := []map[string]any{
		{"port": 25, "protocol": "tcp", "service": "SMTP", "risk": "high", "description": "Outgoing spam / mail relay"},
		{"port": 465, "protocol": "tcp", "service": "SMTPS", "risk": "medium", "description": "Encrypted SMTP submission"},
		{"port": 587, "protocol": "tcp", "service": "SMTP Submission", "risk": "medium", "description": "Mail submission"},
		{"port": 2525, "protocol": "tcp", "service": "Alt SMTP", "risk": "medium", "description": "Alternate mail relay"},
		{"port": 23, "protocol": "tcp", "service": "Telnet", "risk": "high", "description": "Cleartext remote shell"},
		{"port": 445, "protocol": "tcp", "service": "SMB", "risk": "high", "description": "Windows file sharing"},
		{"port": 3389, "protocol": "tcp", "service": "RDP", "risk": "medium", "description": "Remote Desktop"},
		{"port": 19, "protocol": "udp", "service": "Chargen", "risk": "high", "description": "UDP amplification vector"},
		{"port": 1900, "protocol": "udp", "service": "SSDP", "risk": "high", "description": "UDP amplification vector"},
		{"port": 11211, "protocol": "udp", "service": "Memcached", "risk": "high", "description": "UDP amplification vector"},
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"ports": ports, "items": ports})
}

func (a *APIPlane) handleListCloudflareIntegrations(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireAny(w, r, "settings.view", "settings.manage", "nodes.create", "nodes.edit")
	if !ok {
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT id, name, coalesce(status,'unknown'), coalesce(root_domain,''), coalesce(zone_id,''),
		       coalesce(config_json::text,'{}'), last_tested_at, coalesce(last_test_message,''), created_at, updated_at
		FROM integrations
		WHERE type = 'cloudflare' AND ($1 = '' OR project_id IS NULL OR project_id = '' OR project_id = $1)
		ORDER BY created_at ASC`, pid)
	list := make([]map[string]any, 0)
	if err != nil {
		storageFailure(w)
		return
	} else {
		for rows.Next() {
			var id, name, st, rdom, zid, cfgRaw, msg string
			var tested sql.NullTime
			var cr, up time.Time
			if err := rows.Scan(&id, &name, &st, &rdom, &zid, &cfgRaw, &tested, &msg, &cr, &up); err != nil {
				rows.Close()
				storageFailure(w)
				return
			}
			cfg := map[string]any{}
			_ = json.Unmarshal([]byte(cfgRaw), &cfg)
			item := map[string]any{
				"id": id, "type": "cloudflare", "name": name, "status": st,
				"root_domain": rdom, "zone_id": zid, "config": cfg,
				"last_test_message": msg, "created_at": cr, "updated_at": up,
			}
			if tested.Valid {
				item["last_tested_at"] = tested.Time
			}
			list = append(list, item)
		}
		if err := rows.Err(); err != nil {
			storageFailure(w)
			return
		}

		_ = rows.Close()
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{
		"configured":   len(list) > 0,
		"enabled":      len(list) > 0,
		"integrations": list,
		"zones":        list,
		"items":        list,
		"count":        len(list),
	})
}

func (a *APIPlane) handleCreateCloudflareIntegration(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("settings.manage") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	pid, allowed := a.requireProject(w, r, op)
	if !allowed {
		return
	}
	var req struct {
		Name       string `json:"name"`
		RootDomain string `json:"root_domain"`
		ZoneID     string `json:"zone_id"`
	}
	if err := decodeJSONLimit(r, &req, 32<<10); err != nil || strings.TrimSpace(req.RootDomain) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "root_domain is required"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = strings.TrimSpace(req.RootDomain)
	}
	id := "cf_" + randomHex(12)
	cfg, _ := json.Marshal(map[string]any{"root_domain": strings.TrimSpace(req.RootDomain), "zone_id": strings.TrimSpace(req.ZoneID)})
	_, err := a.db.ExecContext(r.Context(), `
		INSERT INTO integrations (id, type, name, config_json, status, root_domain, zone_id, project_id, created_at, updated_at)
		VALUES ($1, 'cloudflare', $2, $3::jsonb, 'configured', $4, $5, NULLIF($6,''), now(), now())`,
		id, name, string(cfg), strings.TrimSpace(req.RootDomain), strings.TrimSpace(req.ZoneID), pid)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "save integration failed"})
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": name, "root_domain": req.RootDomain, "zone_id": req.ZoneID, "status": "configured"})
}

func (a *APIPlane) handleDeleteCloudflareIntegration(w http.ResponseWriter, r *http.Request, id string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("settings.manage") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	result, err := a.db.ExecContext(r.Context(), `DELETE FROM integrations WHERE id = $1 AND type = 'cloudflare'`, id)
	if !changedRow(w, result, err) {
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (a *APIPlane) handleListServiceIdentities(w http.ResponseWriter, r *http.Request) {
	op, pid, ok := a.abuseProject(w, r)
	if !ok {
		return
	}
	compact := r.URL.Query().Get("view") == "items"
	var total int64
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT id, coalesce(user_uuid,''), coalesce(username,''), coalesce(identity_class,''),
		       coalesce(service_role,''), coalesce(internal_squad_name,''), protected_from_auto_actions,
		       coalesce(status,'active'), created_at,count(*) OVER()
		FROM service_identities WHERE connection_id IN (SELECT id FROM remnawave_connections WHERE project_id=$1) ORDER BY created_at DESC,id LIMIT 100`, pid)
	list := make([]map[string]any, 0)
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, uUUID, uname, cls, role, squad, st string
		var prot bool
		var cr time.Time
		if rows.Scan(&id, &uUUID, &uname, &cls, &role, &squad, &prot, &st, &cr, &total) == nil {
			list = append(list, map[string]any{
				"id": id, "user_uuid": uUUID, "username": uname, "identity_class": cls,
				"service_role": role, "internal_squad_name": squad, "protected_from_auto_actions": prot,
				"status": st, "created_at": cr,
			})
		} else {
			storageFailure(w)
			return
		}
	}
	if rows.Err() != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	if _, ok := a.confirmAbuseRead(w, r, op, pid); !ok {
		return
	}
	if compact {
		writeJSON(w, http.StatusOK, map[string]any{"project": pid, "items": list, "total": total})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"identities": list, "service_identities": list, "items": list})
}

// Engine history has no project_id. Only show orders whose complete set
// of nodes can still be attributed to the selected project.
const legacyRolloutScope = `EXISTS (
 SELECT 1 FROM agent_update_rollout_nodes r LEFT JOIN nodes n ON n.id=r.node_id
 WHERE r.rollout_id=job.id HAVING bool_and(n.project_id IS NOT DISTINCT FROM $1)
)`

func (a *APIPlane) handleListAgentRollouts(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	project, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	list, err := a.listRollouts(r.Context(), project)
	if err != nil {
		storageFailure(w)
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT id, coalesce(requested_version,''), coalesce(target_version,''), coalesce(status,''),
		       max_parallel, canary_size, stop_on_failure, coalesce(error_message,''),
		       coalesce(created_by,''), created_at, updated_at, finished_at
		FROM agent_update_rollouts job WHERE `+legacyRolloutScope+` ORDER BY created_at DESC LIMIT 30`, project)
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, reqV, tgtV, st, errMsg, by string
		var maxP, canS int
		var stopFail bool
		var cr, up time.Time
		var fin sql.NullTime
		if err := rows.Scan(&id, &reqV, &tgtV, &st, &maxP, &canS, &stopFail, &errMsg, &by, &cr, &up, &fin); err != nil {
			storageFailure(w)
			return
		}
		item := map[string]any{
			"id": id, "requested_version": reqV, "target_version": tgtV, "status": st,
			"max_parallel": maxP, "canary_size": canS, "stop_on_failure": stopFail,
			"error_message": errMsg, "created_by": by, "created_at": cr, "updated_at": up,
		}
		if fin.Valid {
			item["finished_at"] = fin.Time
		}
		list = append(list, item)
	}
	if rows.Err() != nil {
		storageFailure(w)
		return
	}
	_ = rows.Close()
	w.Header().Set("X-Axottle-Engine", "native-go")
	sort.SliceStable(list, func(i, j int) bool {
		return list[i]["created_at"].(time.Time).After(list[j]["created_at"].(time.Time))
	})
	if len(list) > 30 {
		list = list[:30]
	}
	out := map[string]any{"rollouts": list, "items": list, "checked_at": time.Now().UTC()}
	if r.URL.Query().Get("candidates") == "1" && op.Can("nodes.operate") && op.Can("nodes.view") {
		version := ""
		if a.RolloutPolicy != nil {
			version, _ = a.RolloutPolicy.Release()
		}
		candidates, err := a.rolloutCandidates(r.Context(), project, nil, version)
		if err != nil {
			storageFailure(w)
			return
		}
		preview := map[string]any{}
		for id, g := range candidates {
			info := map[string]any{"eligible": g.Reason == "", "agent_status": g.Status, "reason": g.Reason, "message": g.Message, "version": g.Version}
			if g.Auto != nil {
				info["auto_update"] = *g.Auto
				info["staged"] = g.Staged
			}
			if g.Reason == "migration_required" && op.IsBootstrapSuperuser && a.install != nil {
				info["migration"] = a.install.migrationCommand(id, g.ID, g.Version, version)
			}
			if g.Heartbeat.Valid {
				info["last_heartbeat_at"] = g.Heartbeat.Time
			}
			preview[id] = info
		}
		out["candidates"], out["target_version"] = preview, version
	}
	writeJSON(w, 200, out)
}

func (a *APIPlane) handleGetAgentRollout(w http.ResponseWriter, r *http.Request, rid string) {
	op, ok := a.requireAny(w, r, "nodes.view", "nodes.operate")
	if !ok {
		return
	}
	project, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	if strings.HasPrefix(rid, "fork_") {
		present, err := a.rolloutTable(r.Context())
		if err != nil {
			storageFailure(w)
			return
		}
		if !present {
			writeJSON(w, 404, map[string]string{"error": "rollout not found"})
			return
		}
		job, _, err := a.refreshRollout(r.Context(), project, rid, "", "")
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, 404, map[string]string{"error": "rollout not found"})
			return
		}
		if err != nil {
			storageFailure(w)
			return
		}
		writeJSON(w, 200, job.view())
		return
	}
	var reqV, tgtV, st, errMsg, by string
	var cr, up time.Time
	err := a.db.QueryRowContext(r.Context(), `
		SELECT coalesce(requested_version,''), coalesce(target_version,''), coalesce(status,''),
		       coalesce(error_message,''), coalesce(created_by,''), created_at, updated_at
		FROM agent_update_rollouts job WHERE job.id=$2 AND `+legacyRolloutScope, project, rid,
	).Scan(&reqV, &tgtV, &st, &errMsg, &by, &cr, &up)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "rollout not found"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	nodes := make([]map[string]any, 0)
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT r.node_id, coalesce(n.name,''), r.ordinal, coalesce(r.phase,''), coalesce(r.status,''), coalesce(r.reason,'')
		FROM agent_update_rollout_nodes r LEFT JOIN nodes n ON n.id = r.node_id
		WHERE r.rollout_id = $1 AND n.project_id=$2 ORDER BY r.ordinal ASC`, rid, project)
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var nid, nname, phase, nst, reason string
		var ord int
		if err := rows.Scan(&nid, &nname, &ord, &phase, &nst, &reason); err != nil {
			storageFailure(w)
			return
		}
		nodes = append(nodes, map[string]any{
			"node_id": nid, "node_name": nname, "ordinal": ord, "phase": phase, "status": nst, "reason": reason,
		})
	}
	if rows.Err() != nil {
		storageFailure(w)
		return
	}
	_ = rows.Close()
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{
		"id": rid, "requested_version": reqV, "target_version": tgtV, "status": st,
		"error_message": errMsg, "created_by": by, "created_at": cr, "updated_at": up, "nodes": nodes,
	})
}
