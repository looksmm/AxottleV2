package nativeengine

import (
	"context"
	"database/sql"
	"net/http"
)

// Count navigation to resources that are still visible. Never persist search
// text (which can include pasted URLs and credentials) or trust a client URL.
func recordSelection(ctx context.Context, db *sql.DB, op *Operator, project, kind, id string) (bool, error) {
	if !op.CanAccessProject(project) || !agentIDPattern.MatchString(id) {
		return false, nil
	}
	var source string
	switch {
	case kind == "node" && op.Can("nodes.view"):
		source = "nodes WHERE status <> 'removed' AND"
	case kind == "unit" && op.Can("connection_units.view"):
		source = "connection_bundles WHERE"
	case kind == "node_group" && op.Can("connection_units.view"):
		source = "node_groups WHERE"
	default:
		return false, nil
	}
	res, err := db.ExecContext(ctx, `INSERT INTO search_hits (admin_id, kind, entity_id, prefix, hits, last_at)
 SELECT $1,$2,id,'',1,now() FROM `+source+` id=$3 AND project_id=$4
 ON CONFLICT(admin_id,kind,entity_id,prefix) DO UPDATE SET hits=least(search_hits.hits,999999)+1,last_at=now()`, op.ID, kind, id, project)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (a *APIPlane) searchHit(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	project, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	var body struct{ Kind, ID, Query string }
	if decodeJSONLimit(r, &body, 8192) != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid search selection"})
		return
	}
	ok, err := recordSelection(r.Context(), a.db, op, project, body.Kind, body.ID)
	if err != nil {
		storageFailure(w)
		return
	}
	if !ok {
		writeJSON(w, 404, map[string]string{"error": "selection unavailable"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
