package nativeengine

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

// FlowCommands runs only after the native API has resolved the operator,
// project and Flow. The optional paired engine has its own dispatch.
type FlowCommands interface {
	Compile(http.ResponseWriter, *http.Request, string, string)
	Apply(http.ResponseWriter, *http.Request, string, string, string)
	Rollout(http.ResponseWriter, *http.Request) bool
}

func (a *APIPlane) flowOperation(w http.ResponseWriter, r *http.Request, id, action string) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Axottle-Engine", "native-go")
	method := http.MethodGet
	if action == "compile" || action == "apply" {
		method = http.MethodPost
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	edit := op.Can("connection_units.edit")
	if (method == http.MethodPost && !op.Can("connection_units.apply")) || (method == http.MethodGet && !op.Can("connection_units.view") && !edit && !op.Can("connection_units.apply")) {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return
	}
	_, project, err := a.loadFlowDoc(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "flow not found"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	if project == "" || !op.allowsResource(r, project) {
		writeJSON(w, 403, map[string]string{"error": "project access denied"})
		return
	}
	if action == "delivery" {
		state, err := publishedDelivery(r.Context(), a.db, project, id)
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "flow not found"})
		} else if err != nil {
			storageFailure(w)
		} else {
			writeJSON(w, http.StatusOK, state)
		}
		return
	}
	if action == "resources" {
		result := map[string]any{"flow_id": id, "project_id": project, "can_edit": edit, "block_types": flowconfig.BlockTypes(false), "pool_types": flowconfig.BlockTypes(true)}
		if edit {
			options, err := tcprelaystore.Available(r.Context(), a.db, project)
			if err != nil {
				result["relay_unavailable"] = true
			} else {
				result["listeners"] = options
			}
		}
		writeJSON(w, 200, result)
		return
	}
	if a.Commands == nil {
		writeJSON(w, 503, map[string]string{"error": "Flow engine unavailable"})
		return
	}
	if action == "apply" {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(9 * time.Minute))
		a.Commands.Apply(w, r, project, id, op.Username)
	} else {
		a.Commands.Compile(w, r, project, id)
	}
}

func (a *APIPlane) poolBlockTypes(w http.ResponseWriter, r *http.Request, id string) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.edit") {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return
	}
	// Pool canvases may omit the project. Derive ownership from the record,
	// then enforce any supplied project selection and the operator's grants.
	var project string
	err := a.db.QueryRowContext(r.Context(), `SELECT coalesce(project_id,'') FROM node_groups WHERE id=$1`, id).Scan(&project)
	if err == sql.ErrNoRows {
		writeJSON(w, 404, map[string]string{"error": "pool not found"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	if project == "" || !op.allowsResource(r, project) {
		writeJSON(w, 403, map[string]string{"error": "project access denied"})
		return
	}
	writeJSON(w, 200, map[string]any{"flow_id": id, "project_id": project, "can_edit": true, "block_types": flowconfig.BlockTypes(true)})
}

// flowPoint serves both the canonical Flow resource and the old bookmark.
// The point service resolves active resources, never draft host references.
func (a *APIPlane) flowPoint(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) < 1 || len(parts) > 2 || !agentIDPattern.MatchString(parts[0]) || len(parts) == 2 && !agentIDPattern.MatchString(parts[1]) {
		http.NotFound(w, r)
		return
	}
	host := ""
	if len(parts) == 2 {
		host = parts[1]
	}
	if r.Method != http.MethodGet && (host == "" || r.Method != http.MethodPut) {
		allow := "GET"
		if host != "" {
			allow += ", PUT"
		}
		w.Header().Set("Allow", allow)
		w.WriteHeader(405)
		return
	}
	op, ok := a.requireAny(w, r, "remnawave.manage")
	if !ok {
		return
	}
	if !op.Can("connection_units.view") {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return
	}
	_, project, err := a.loadFlowDoc(r.Context(), parts[0])
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	if project == "" || !op.allowsResource(r, project) {
		writeJSON(w, 403, map[string]string{"error": "project access denied"})
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	a.PointJSON.Serve(w, r, project, parts[0], host, func(id string) int {
		if !op.Can("remnawave.view") {
			return 403
		}
		var present bool
		if a.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT FROM remnawave_connections WHERE project_id=$1 AND id=$2)`, project, id).Scan(&present) != nil {
			return 503
		}
		if !present {
			return 404
		}
		return 200
	}, func(id string) string {
		var name string
		if a.db.QueryRowContext(r.Context(), `SELECT name FROM node_groups WHERE project_id=$1 AND id=$2 AND type='transit_pool'`, project, id).Scan(&name) != nil {
			return ""
		}
		return name
	})
}
