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

func (a *APIPlane) fleetAvailable(op *Operator) bool {
	return op.Can("nodes.operate") && op.Can("nodes.view") && a.Workspace != nil && a.Workspace.FleetReady()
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
		var run, restore bool
		if backupReader(op) && a.Workspace != nil {
			access, err := a.Workspace.ArchivesReady(r.Context(), op.ID, op.Can("backups.manage"), op.Can("backups.restore"))
			if err != nil {
				storageFailure(w)
				return true
			}
			run, restore = access.CanCreate(), access.CanRestore()
		}
		project := false
		if r.Header.Get("X-Axottle-Project") != "" {
			id, ok := a.requireProject(w, r, op)
			if !ok {
				return true
			}
			if err := a.db.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT FROM projects WHERE id=$1)", id).Scan(&project); err != nil {
				storageFailure(w)
				return true
			}
			if !project {
				writeJSON(w, 403, map[string]string{"error": "project access denied"})
				return true
			}
		}
		fleet := project && a.fleetAvailable(op)
		agentVersion := ""
		if project && op.Can("nodes.operate") && a.RolloutPolicy != nil {
			agentVersion, _ = a.RolloutPolicy.Release()
		}
		wizard := project && canSetup(op) && a.install != nil && installOrigin.MatchString(a.install.origin) && a.install.bundle != nil
		writeJSON(w, 200, map[string]any{"engine": "embedded", "mcp": project && op.Can("nodes.view") && op.Can("connection_units.view"), "flow_edit": project && op.Can("connection_units.edit"), "flow_apply": project && op.Can("connection_units.apply"),
			"backup_history": backupReader(op), "backup_restore": restore, "backup_run": run, "node_wizard": wizard,
			"remnawave_inspector": project && op.Can("remnawave.view"), "user_schedule": project && op.Can("remnawave.manage"), "agent_rollout_version": agentVersion, "flow_studio": project && op.Can("connection_units.view"), "telegram_invite": false, "fleet_enrollment": fleet, "cloud_init_campaign": fleet, "onboarding": project, "onboarding_endpoint": "/api/v1/workspace/checklist"})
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
		// This compatibility endpoint only reports older campaign tokens.
		// Issuing per-node credentials is handled by the workspace service.
		var count int
		var expiry sql.NullTime
		err := a.db.QueryRowContext(r.Context(), `SELECT count(*),max(expires_at) FROM agent_enrollment_tokens
   WHERE project_id=$1 AND token_kind=$2 AND revoked_at IS NULL AND expires_at>now()`, project, kind).Scan(&count, &expiry)
		if err != nil {
			storageFailure(w)
			return true
		}
		state := map[string]any{"available": a.fleetAvailable(op), "campaign": nil, "legacy_tokens": count, "endpoint": "/api/v1/workspace/fleet"}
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
