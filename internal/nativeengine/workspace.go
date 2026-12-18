package nativeengine

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// Installation-wide history must never be exposed to a project-only operator.
// Keep storage locations, provider configuration, logs and keys off the wire.
func backupReader(op *Operator) bool {
	return op != nil && (op.IsBootstrapSuperuser || op.GlobalProjects) && op.Can("backups.view")
}

func (a *APIPlane) workspaceRead(w http.ResponseWriter, r *http.Request) bool {
	if a.HasEngine {
		return false
	}
	p := r.URL.Path
	if p == "/api/v1/auth/telegram-channel-invite/claim" && r.Method == http.MethodPost {
		if _, ok := a.requireOperator(w, r); ok {
			// This distribution does not issue upstream Telegram invitations.
			writeJSON(w, 200, map[string]any{"show": false, "available": false})
		}
		return true
	}
	if r.Method != http.MethodGet {
		return false
	}
	switch p {
	case "/api/v1/engine/capabilities", "/api/v1/engine/backups", "/api/v1/onboarding", "/api/v1/agent/fleet-enrollment", "/api/v1/agent/cloud-init-campaign":
	default:
		return false
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Axottle-Engine", "native-go")
	op, ok := a.requireOperator(w, r)
	if !ok {
		return true
	}
	switch p {
	case "/api/v1/engine/capabilities":
		global := op.GlobalProjects || op.IsBootstrapSuperuser
		fleet := op.Can("nodes.operate") && op.Can("nodes.view")
		writeJSON(w, 200, map[string]any{"engine": "embedded", "mcp": op.Can("nodes.view") && op.Can("connection_units.view"), "flow_edit": op.Can("connection_units.edit"), "flow_apply": op.Can("connection_units.apply"),
			"backup_history": backupReader(op), "backup_restore": global && op.Can("backups.view") && op.Can("backups.restore"), "backup_run": global && op.Can("backups.view") && op.Can("backups.manage"), "node_wizard": op.Can("nodes.create"),
			"telegram_invite": false, "fleet_enrollment": fleet, "cloud_init_campaign": fleet, "onboarding": true, "onboarding_endpoint": "/api/v1/workspace/checklist"})
	case "/api/v1/engine/backups":
		if !backupReader(op) {
			writeJSON(w, 403, map[string]string{"error": "global backups.view permission required"})
			return true
		}
		a.backupHistory(w, r)
	case "/api/v1/onboarding":
		// The retired tutorial provisions an upstream test subscription. Return
		// its saved position separately, without replaying it on every navigation.
		var step, track, status string
		err := a.db.QueryRowContext(r.Context(), "SELECT step,track,status FROM admin_onboarding WHERE admin_id=$1", op.ID).Scan(&step, &track, &status)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			storageFailure(w)
			return true
		}
		writeJSON(w, 200, map[string]any{"available": false, "status": "unavailable", "steps": []string{}, "saved": map[string]string{"status": status, "track": track, "step": step}})
	default:
		if !op.Can("nodes.view") {
			writeJSON(w, 403, map[string]string{"error": "nodes.view required"})
			return true
		}
		project, ok := a.requireProject(w, r, op)
		if !ok {
			return true
		}
		kind := "fleet"
		if p == "/api/v1/agent/cloud-init-campaign" {
			kind = "cloud_init"
		}
		// A legacy token is evidence of a previous campaign, not authority to
		// issue more credentials. Only the single-node installer can enroll here.
		var count int
		var expiry sql.NullTime
		err := a.db.QueryRowContext(r.Context(), `SELECT count(*),max(expires_at) FROM agent_enrollment_tokens
   WHERE project_id=$1 AND token_kind=$2 AND revoked_at IS NULL AND expires_at>now()`, project, kind).Scan(&count, &expiry)
		if err != nil {
			storageFailure(w)
			return true
		}
		state := map[string]any{"available": op.Can("nodes.operate"), "campaign": nil, "legacy_tokens": count, "endpoint": "/api/v1/workspace/fleet"}
		if expiry.Valid {
			state["last_expiry"] = expiry.Time
		}
		writeJSON(w, 200, state)
	}
	return true
}

func (a *APIPlane) backupHistory(w http.ResponseWriter, r *http.Request) {
	var profiles, runs json.RawMessage
	err := a.db.QueryRowContext(r.Context(), `
 SELECT
 coalesce((SELECT json_agg(p ORDER BY p.name,p.id) FROM
 (SELECT id,name,target_type,schedule,encrypted,retention_count,enabled FROM backup_profiles) p),'[]'::json),
 coalesce((SELECT json_agg(h ORDER BY h.created_at DESC,h.id) FROM
 (SELECT id,profile_id,status,target_type,size_bytes,created_at,finished_at FROM backup_runs
 ORDER BY created_at DESC,id LIMIT 100) h),'[]'::json)`).Scan(&profiles, &runs)
	if err != nil {
		storageFailure(w)
		return
	}
	writeJSON(w, 200, map[string]any{"profiles": profiles, "runs": runs, "read_only": true, "checked_at": time.Now().UTC()})
}
