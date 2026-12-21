package nativeengine

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/projects"
)

type projectChange struct {
	projects.UpdateRequest
	Expected json.RawMessage `json:"expected_updated_at"`
}

func parseProjectChange(r *http.Request, create bool) (projects.UpdateRequest, time.Time, bool) {
	var body projectChange
	var expected time.Time
	if decodeJSONLimit(r, &body, 16<<10) != nil || (create && body.Name == nil) {
		return projects.UpdateRequest{}, expected, false
	}
	// Keep old PATCH clients compatible, but never silently ignore a supplied
	// revision that cannot be verified. Preserve the full PostgreSQL precision.
	if body.Expected != nil && (create || json.Unmarshal(body.Expected, &expected) != nil || expected.IsZero()) {
		return projects.UpdateRequest{}, expected, false
	}
	req, err := body.Validate()
	if err != nil {
		return req, expected, false
	}
	for _, v := range []*string{req.Name, req.Description} {
		if v != nil && strings.ContainsRune(*v, 0) {
			return req, expected, false
		}
	}
	return req, expected, true
}

func canWriteProject(op *Operator, id string) bool {
	if id == "" {
		return op.IsBootstrapSuperuser
	}
	return op.Can("settings.manage") && op.CanAccessProject(id)
}

// An empty ID represents POST. PATCH always uses the project in the path.
// Return the exact version committed by this request, without a second GET.
func (a *APIPlane) writeProject(w http.ResponseWriter, r *http.Request, id string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	deny := func() { writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"}) }
	if !canWriteProject(op, id) {
		deny()
		return
	}
	create := id == ""
	req, expected, ok := parseProjectChange(r, create)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid project"})
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	p := projectRow{ID: id, Versioned: true}
	if !create {
		err = tx.QueryRowContext(ctx, `SELECT name,coalesce(description,''),created_at,updated_at
    FROM projects WHERE id=$1 FOR UPDATE`, id).Scan(&p.Name, &p.Description, &p.Created, &p.Updated)
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
			return
		}
		if err != nil {
			storageFailure(w)
			return
		}
	}
	// Grants or membership can change during request upload or while waiting
	// for the project lock. Keep the refreshed authorization through commit.
	locked, _, ok := a.authenticateOperator(r, tx)
	if !ok || locked.ID != op.ID || !canWriteProject(locked, id) {
		deny()
		return
	}
	if !expected.IsZero() && !p.Updated.Equal(expected) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "project changed", "code": "project.changed"})
		return
	}
	action := "project.updated"
	if create {
		action = "project.created"
		p.ID = "project_" + randomHex(16)
		err = tx.QueryRowContext(ctx, `INSERT INTO projects(id,name,description)
   VALUES($1,$2,coalesce($3,'')) RETURNING name,description,created_at,updated_at`,
			p.ID, req.Name, req.Description).Scan(&p.Name, &p.Description, &p.Created, &p.Updated)
	} else if (req.Name == nil || *req.Name == p.Name) && (req.Description == nil || *req.Description == p.Description) {
		// A no-op neither changes the version nor creates a misleading audit event.
		w.Header().Set("X-Axottle-Engine", "native-go")
		writeJSON(w, http.StatusOK, p)
		return
	} else {
		err = tx.QueryRowContext(ctx, `UPDATE projects SET name=coalesce($2,name),description=coalesce($3,description),
    updated_at=greatest(clock_timestamp(),updated_at+interval '1 microsecond')
    WHERE id=$1 RETURNING name,description,updated_at`, id, req.Name, req.Description).Scan(&p.Name, &p.Description, &p.Updated)
	}
	if err != nil {
		storageFailure(w)
		return
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_log
  (actor_type,actor_id,action,resource_type,resource_id,resource_name,status,metadata_json)
  VALUES('admin',$1,$2,'project',$3,$4,'ok',jsonb_build_object('project_id',$3::text))`,
		locked.Username, action, p.ID, p.Name)
	if err != nil || tx.Commit() != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, p)
}
