package nativeengine

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/healthstore"
	"github.com/looksmm/AxottleV2-sdk/healthpolicy"
)

func canManagePolicy(op *Operator) bool {
	// Health settings affect every project. A grant on one project cannot
	// stop diagnostics for the rest of the installation.
	return (op.GlobalProjects || op.IsBootstrapSuperuser) && (op.Can("settings.manage") || op.Can("health.manage"))
}
func (a *APIPlane) policyReader(w http.ResponseWriter, r *http.Request) (*Operator, bool) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return nil, false
	}
	if !op.Can("settings.view") && !op.Can("health.view") && !op.Can("settings.manage") && !op.Can("health.manage") {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return nil, false
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Axottle-Engine", "native-go")
	return op, true
}
func policyReply(w http.ResponseWriter, op *Operator, p healthpolicy.Policy, version string) {
	writeJSON(w, 200, struct {
		healthpolicy.Policy
		Revision  string `json:"revision"`
		CanManage bool   `json:"can_manage"`
		Enabled   bool   `json:"enabled"`
		AI        string `json:"ai_trigger_policy"`
	}{p, version, canManagePolicy(op), p.Scheduler, "disabled"})
}
func (a *APIPlane) handleGetHealthSettings(w http.ResponseWriter, r *http.Request) {
	op, ok := a.policyReader(w, r)
	if !ok {
		return
	}
	p, v, err := healthstore.Load(r.Context(), a.db)
	if err != nil {
		storageFailure(w)
		return
	}
	policyReply(w, op, p, v)
}
func (a *APIPlane) handleUpdateHealthSettings(w http.ResponseWriter, r *http.Request) {
	op, ok := a.policyReader(w, r)
	if !ok {
		return
	}
	if !canManagePolicy(op) {
		writeJSON(w, 403, map[string]string{"error": "global permission required"})
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<10))
	var body map[string]json.RawMessage
	if err != nil || json.Unmarshal(raw, &body) != nil || body == nil {
		writeJSON(w, 400, map[string]string{"error": "invalid policy"})
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(781624589707)"); err != nil {
		storageFailure(w)
		return
	}
	before, v, err := healthstore.Load(ctx, tx)
	if err != nil {
		storageFailure(w)
		return
	}
	if rev, ok := body["revision"]; ok {
		var supplied string
		if json.Unmarshal(rev, &supplied) != nil || v != supplied {
			writeJSON(w, 409, map[string]string{"error": "policy changed"})
			return
		}
		delete(body, "revision")
		raw, _ = json.Marshal(body)
	}
	p, err := before.Apply(raw, true)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	prior, _ := json.Marshal(before)
	saved, _ := json.Marshal(p)
	var at time.Time
	err = tx.QueryRowContext(ctx, `INSERT INTO system_settings(key,value_json,updated_at)
 VALUES('health.settings',$1::jsonb,clock_timestamp()) ON CONFLICT(key) DO UPDATE SET
 value_json=excluded.value_json,updated_at=clock_timestamp() RETURNING updated_at`, saved).Scan(&at)
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,resource_name,summary,status,metadata_json)
 VALUES('admin',$1,'health.settings.update','settings','health.settings','Health','Обновлены настройки мониторинга','ok',jsonb_build_object('before',$2::jsonb,'after',$3::jsonb))`, op.Username, prior, saved)
	}
	if err != nil || tx.Commit() != nil {
		storageFailure(w)
		return
	}
	policyReply(w, op, p, at.UTC().Format(time.RFC3339Nano))
}

// Worker heartbeats are scoped to the current workspace, independent of the
// global policy. An installed but stopped worker must never look healthy.
func (a *APIPlane) handleHealthRuntime(w http.ResponseWriter, r *http.Request) {
	op, ok := a.policyReader(w, r)
	if !ok {
		return
	}
	pid, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	ctx := r.Context()
	now := time.Now().UTC()
	workers := map[string]any{"watch": nil, "tunnels": nil, "now": now}
	var installed bool
	if err := a.db.QueryRowContext(ctx, `SELECT to_regclass('axottle_watch.runtime') IS NOT NULL`).Scan(&installed); err != nil {
		storageFailure(w)
		return
	}
	for _, kind := range []string{"watch", "tunnels"} {
		query := `SELECT value_json,updated_at FROM system_settings WHERE key='health.tunnels.'||$1`
		if kind == "watch" {
			if !installed {
				continue
			}
			query = `SELECT value_json,updated_at FROM axottle_watch.runtime WHERE singleton AND EXISTS(SELECT FROM axottle_watch.scope WHERE project_id=$1)`
		}
		var raw []byte
		var at time.Time
		err := a.db.QueryRowContext(ctx, query, pid).Scan(&raw, &at)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		var status healthpolicy.Runtime
		if err != nil || json.Unmarshal(raw, &status) != nil {
			storageFailure(w)
			return
		}
		workers[kind] = map[string]any{"at": at, "fresh": now.Sub(at) < 2*time.Minute && at.Sub(now) < time.Minute, "status": status}
	}
	writeJSON(w, 200, workers)
}
