package nativeengine

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2/internal/releasechannel"
)

func (a *APIPlane) handleExtraReads(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	switch {
	case r.Method == http.MethodPost && p == "/api/v1/client-events":
		w.Header().Set("X-Axottle-Engine", "native-go")
		w.WriteHeader(http.StatusNoContent)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/agent/releases/latest":
		a.handleAgentReleaseLatest(w, r)
		return true
	case r.Method == http.MethodGet && (p == "/api/v1/geo-assets/profiles" || p == "/api/v1/abuse/qos-overrides"):
		if a.HasEngine {
			return false
		}
		a.handleProjectInventory(w, r, p == "/api/v1/geo-assets/profiles")
		return true
	case p == "/api/v1/auth/telegram-channel-invite/claim":
		return a.engineOnly(w, r)
	}

	if rest, ok := strings.CutPrefix(p, "/api/v1/nodes/"); ok && r.Method == http.MethodGet {
		parts := strings.Split(rest, "/")
		if len(parts) < 2 || !agentIDPattern.MatchString(parts[0]) {
			return false
		}
		nodeID := parts[0]
		switch {
		case len(parts) == 2 && parts[1] == "events":
			a.handleGetNodeEvents(w, r, nodeID)
			return true
		case len(parts) == 2 && parts[1] == "suppression":
			a.handleGetNodeSuppression(w, r, nodeID)
			return true
		case len(parts) == 2 && parts[1] == "scanner-guard":
			return a.engineOnly(w, r)
		case len(parts) == 3 && parts[1] == "agent" && parts[2] == "metrics":
			a.handleGetNodeMetrics(w, r, nodeID)
			return true
		case len(parts) == 3 && parts[1] == "agent" && parts[2] == "services":
			a.handleGetNodeServices(w, r, nodeID)
			return true
		case len(parts) == 3 && parts[1] == "agent" && parts[2] == "systemd":
			a.handleSystemd(w, r, nodeID, false)
			return true
		case len(parts) == 4 && parts[1] == "agent" && parts[2] == "systemd" && parts[3] == "journal":
			a.handleSystemd(w, r, nodeID, true)
			return true
		case len(parts) == 3 && parts[1] == "agent" && parts[2] == "host":
			a.handleGetNodeAgentHost(w, r, nodeID)
			return true
		}
	}
	return false
}

func (a *APIPlane) handleSystemd(w http.ResponseWriter, r *http.Request, nodeID string, journal bool) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.view") || journal && !op.Can("nodes.operate") {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return
	}
	if _, code := a.verifyNodeAccess(r.Context(), op, r, nodeID); code != 200 {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	unit := strings.TrimSpace(r.URL.Query().Get("unit"))
	payload := map[string]any{}
	kind := "systemd.inspect"
	if unit != "" {
		payload["unit"] = unit
	}
	if journal {
		if unit == "" {
			writeJSON(w, 400, map[string]string{"error": "service name required"})
			return
		}
		kind = "systemd.journal"
		lines := 100
		if raw := r.URL.Query().Get("lines"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 300 {
				writeJSON(w, 400, map[string]string{"error": "invalid journal length"})
				return
			}
			lines = n
		}
		since, priority := r.URL.Query().Get("since"), r.URL.Query().Get("priority")
		if since == "" {
			since = "1h"
		}
		if priority == "" {
			priority = "all"
		}
		payload = map[string]any{"unit": unit, "since": since, "priority": priority, "lines": lines}
	}
	var report map[string]any
	if unit == "" {
		var raw []byte
		err := a.db.QueryRowContext(r.Context(), `SELECT result_json FROM agent_tasks WHERE node_id=$1 AND kind='systemd.inspect'
			AND coalesce(payload_json->>'unit','')='' AND status='succeeded' AND finished_at>now()-interval '15 seconds'
			ORDER BY finished_at DESC LIMIT 1`, nodeID).Scan(&raw)
		if err == nil {
			_ = json.Unmarshal(raw, &report)
		} else if !errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, 500, map[string]string{"error": "systemd snapshot lookup failed"})
			return
		}
	}
	if report == nil {
		var online bool
		err := a.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM agents WHERE node_id=$1 AND status='online')`, nodeID).Scan(&online)
		if err != nil || !online {
			writeJSON(w, 503, map[string]string{"error": "Снимок systemd недоступен. Проверьте связь с агентом."})
			return
		}
		_, result, message, err := a.runAgentTaskSync(r.Context(), nodeID, kind, payload, op.Username, 15*time.Second)
		if err != nil || message != "" || result == nil {
			writeJSON(w, 502, map[string]string{"error": "Агент не смог получить данные systemd."})
			return
		}
		report = result
	}
	ts, err := time.Parse(time.RFC3339, strField(report, "captured_at"))
	if err != nil || ts.IsZero() {
		writeJSON(w, 502, map[string]string{"error": "Некорректная дата снимка systemd."})
		return
	}
	if journal {
		if _, ok := report["entries"].([]any); !ok {
			writeJSON(w, 502, map[string]string{"error": "В ответе агента отсутствует журнал службы."})
			return
		}
	} else if unit == "" {
		if _, ok := report["units"].([]any); !ok {
			writeJSON(w, 502, map[string]string{"error": "В снимке systemd отсутствует список служб."})
			return
		}
	}
	writeJSON(w, 200, report)
}

func (a *APIPlane) handleAgentReleaseLatest(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireOperator(w, r); !ok {
		return
	}
	var target, tag string
	if a.RolloutPolicy != nil {
		target, tag = a.RolloutPolicy.Release()
	}
	if target == "" {
		writeJSON(w, 503, map[string]string{"error": "no signed Agent release paired with this panel"})
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	repository := releasechannel.Repository
	if a.install != nil && a.install.repository != "" {
		repository = a.install.repository
	}
	writeJSON(w, 200, map[string]any{"version": target, "tag_name": tag, "repository": repository, "source": "paired", "checked_at": time.Now().UTC()})
}

func (a *APIPlane) handleGetNodeEvents(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.view") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	if _, code := a.verifyNodeAccess(r.Context(), op, r, nodeID); code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			limit = max(1, min(200, n))
		}
	}
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT id, coalesce(agent_id,''), kind, severity, coalesce(message,''), coalesce(details_json::text,'{}'), created_at
		FROM node_events
		WHERE node_id = $1
		ORDER BY created_at DESC
		LIMIT $2`, nodeID, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "events unavailable"})
		return
	}
	defer rows.Close()
	list := make([]map[string]any, 0)
	for rows.Next() {
		var id int64
		var agentID, kind, sev, msg, detRaw string
		var created time.Time
		if err := rows.Scan(&id, &agentID, &kind, &sev, &msg, &detRaw, &created); err != nil {
			rows.Close()
			storageFailure(w)
			return
		}
		det := map[string]any{}
		_ = json.Unmarshal([]byte(detRaw), &det)
		list = append(list, map[string]any{
			"id":         id,
			"node_id":    nodeID,
			"agent_id":   agentID,
			"kind":       kind,
			"severity":   sev,
			"message":    msg,
			"details":    det,
			"created_at": created,
		})
	}
	if err := rows.Err(); err != nil {
		storageFailure(w)
		return
	}

	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"events": list})
}

func (a *APIPlane) handleGetNodeSuppression(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.view") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	if _, code := a.verifyNodeAccess(r.Context(), op, r, nodeID); code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}

	var id, reason, createdBy, state string
	var supHealth, supCU, supAbuse, supTg bool
	var expiresAt sql.NullTime
	var createdAt, updatedAt time.Time
	err := a.db.QueryRowContext(r.Context(), `
		SELECT id, suppress_health, suppress_cu, suppress_abuse, suppress_telegram,
		       coalesce(reason,''), expires_at, coalesce(created_by,''), created_at, updated_at, state
		FROM node_suppressions
		WHERE node_id = $1 AND state = 'active' AND (expires_at IS NULL OR expires_at > now())
		ORDER BY created_at DESC LIMIT 1`, nodeID,
	).Scan(&id, &supHealth, &supCU, &supAbuse, &supTg, &reason, &expiresAt, &createdBy, &createdAt, &updatedAt, &state)

	w.Header().Set("X-Axottle-Engine", "native-go")
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]any{
			"suppressed":  false,
			"active":      false,
			"suppression": nil,
		})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "suppression lookup failed"})
		return
	}
	obj := map[string]any{
		"id":                id,
		"node_id":           nodeID,
		"suppress_health":   supHealth,
		"suppress_cu":       supCU,
		"suppress_abuse":    supAbuse,
		"suppress_telegram": supTg,
		"reason":            reason,
		"created_by":        createdBy,
		"created_at":        createdAt,
		"updated_at":        updatedAt,
		"state":             state,
	}
	if expiresAt.Valid {
		obj["expires_at"] = expiresAt.Time
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"suppressed":  true,
		"active":      true,
		"suppression": obj,
	})
}

func (a *APIPlane) handleGetNodeAgentHost(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.view") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	project, code := a.verifyNodeAccess(r.Context(), op, r, nodeID)
	if code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}

	var host json.RawMessage
	err := a.db.QueryRowContext(r.Context(), `
    SELECT jsonb_build_object('node_id',n.id,'agent_status',`+agentStatusSQL+`) ||
      CASE WHEN a.id IS NULL THEN '{}'::jsonb ELSE jsonb_strip_nulls(jsonb_build_object(
        'hostname',a.hostname,'os_family',a.os_family,'os_distro',a.os_distro,'os_version',a.os_version,
        'kernel_version',a.kernel_version,'arch',a.arch,'agent_version',a.agent_version,
        'last_heartbeat_at',`+nodeHeartbeat+`,'metrics_at',m.ts)) END ||
      CASE WHEN `+nodeMetricFresh+`
      THEN jsonb_build_object(
        'cpu_percent',`+validCPU+`,'mem_percent',`+validMemory+`,'disk_percent',`+validDisk+`,
        'load_avg_1',m.load_avg_1,'load_avg_5',m.load_avg_5,'load_avg_15',m.load_avg_15,
        'mem_total_bytes',m.mem_total_bytes,'mem_used_bytes',CASE WHEN (`+validMemory+`) IS NOT NULL THEN m.mem_used_bytes END,
        'swap_total_bytes',m.swap_total_bytes,'swap_used_bytes',m.swap_used_bytes,
        'disk_total_bytes',m.disk_total_bytes,'disk_used_bytes',CASE WHEN (`+validDisk+`) IS NOT NULL THEN m.disk_used_bytes END,
        'net_rx_bps',CASE WHEN m.net_rx_bps BETWEEN 0 AND 1e13 AND m.extra_json->>'rx_missing' IS DISTINCT FROM 'true' THEN m.net_rx_bps END,
        'net_tx_bps',CASE WHEN m.net_tx_bps BETWEEN 0 AND 1e13 AND m.extra_json->>'tx_missing' IS DISTINCT FROM 'true' THEN m.net_tx_bps END,
        'uptime_seconds',nullif(m.uptime_seconds,0)) ELSE '{}'::jsonb END
    FROM nodes n
    LEFT JOIN agents a ON a.node_id=n.id AND a.role='node' AND n.management_mode IS DISTINCT FROM 'agentless'
    `+nodeLatestMetric+`
    WHERE n.id=$1 AND n.project_id=$2 AND n.status<>'removed'`, nodeID, project).Scan(&host)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "node unavailable"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"host": host})
}

func writeInventory(w http.ResponseWriter, row *sql.Row, key string) {
	var items json.RawMessage
	if err := row.Scan(&items); err != nil || !json.Valid(items) {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, 200, map[string]any{key: items, "items": items})
}

func (a *APIPlane) handleProjectInventory(w http.ResponseWriter, r *http.Request, geo bool) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	pid, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	if geo {
		if !op.Can("nodes.view") {
			writeJSON(w, 403, map[string]string{"error": "permission required"})
			return
		}
		writeInventory(w, a.db.QueryRowContext(r.Context(), `SELECT coalesce(jsonb_agg(to_jsonb(p) ORDER BY name,id),'[]') FROM geo_asset_profiles p WHERE project_id=$1`, pid), "profiles")
		return
	}
	if !op.allowsResource(r, pid) || (!op.Can("abuse.view") && !op.Can("abuse.manage")) {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Axottle-Engine", "native-go")
	compact := r.URL.Query().Get("view") == "items"
	fields := "to_jsonb(q)"
	if compact {
		fields = `jsonb_build_object('id',q.id,'node_id',n.id,'node_name',n.name,'rate_kbps',q.rate_kbps,
 'user_username',q.user_username,'user_uuid',CASE WHEN trim(q.user_username)='' THEN q.user_uuid ELSE '' END,
 'expires_at',q.expires_at,'state',q.state)`
	}
	var items json.RawMessage
	var total int64
	err := a.db.QueryRowContext(r.Context(), `SELECT coalesce(jsonb_agg(`+fields+` ORDER BY q.created_at DESC,q.id),'[]'), count(*)
 FROM abuse_qos_overrides q JOIN nodes n ON q.node_id=n.id WHERE n.project_id=$1
 AND q.state='active' AND q.revoked_at IS NULL AND (q.expires_at IS NULL OR q.expires_at>now())`, pid).Scan(&items, &total)
	if err != nil || !json.Valid(items) {
		storageFailure(w)
		return
	}
	if _, ok := a.confirmAbuseRead(w, r, op, pid); !ok {
		return
	}
	if compact {
		writeJSON(w, http.StatusOK, map[string]any{"project": pid, "items": items, "total": total})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "overrides": items})
}
