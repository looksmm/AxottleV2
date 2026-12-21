package nativeengine

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/projects"
)

// The directory, project switcher and detail page share one visibility policy.
// An omitted count means the operator cannot see that information.
type projectRow struct {
	ID           string               `json:"id"`
	Name         string               `json:"name"`
	Description  string               `json:"description"`
	Created      time.Time            `json:"created_at"`
	Updated      time.Time            `json:"updated_at"`
	Versioned    bool                 `json:"versioned"`
	Nodes        *int64               `json:"node_count,omitempty"`
	Agentless    *int64               `json:"agentless_count,omitempty"`
	Connection   *projects.Connection `json:"connection,omitempty"`
	ConnectionID string               `json:"connection_id,omitempty"`
}

func (a *APIPlane) handleProjects(w http.ResponseWriter, r *http.Request, id string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if id != "" && (!agentIDPattern.MatchString(id) || !op.CanAccessProject(id)) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	rows, err := a.projectDirectory(r.Context(), op, id)
	if err != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	if id == "" {
		writeJSON(w, http.StatusOK, map[string]any{"projects": rows})
	} else if len(rows) == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
	} else {
		writeJSON(w, http.StatusOK, rows[0])
	}
}

func (a *APIPlane) projectDirectory(ctx context.Context, op *Operator, id string) ([]projectRow, error) {
	// New installations can have projects before the inventory is initialized.
	// Look up optional relations in this schema, not in another tenant's schema.
	inventory := op.Can("nodes.view")
	connections := op.Can("remnawave.view") || op.Can("remnawave.manage")
	var hasNodes, hasMode, hasConnections bool
	if inventory || connections {
		err := a.db.QueryRowContext(ctx, `SELECT to_regclass('nodes') IS NOT NULL,
    EXISTS(SELECT FROM pg_attribute WHERE attrelid=to_regclass('nodes') AND attname='management_mode' AND NOT attisdropped),
    to_regclass('remnawave_connections') IS NOT NULL`).Scan(&hasNodes, &hasMode, &hasConnections)
		if err != nil {
			return nil, err
		}
	}
	// Scope the aggregates first. Even without an index on nodes.project_id
	// this counts the visible inventory in one pass instead of once per project.
	columns := `p.id,p.name,coalesce(p.description,''),p.created_at,p.updated_at`
	joins := ""
	if inventory && hasNodes {
		withoutAgent := "NULL::bigint"
		if hasMode {
			withoutAgent = "count(*) FILTER(WHERE n.management_mode='agentless')"
		}
		columns += `,coalesce(n.total,0),n.agentless`
		joins += `
   LEFT JOIN (
     SELECT n.project_id,count(*) AS total,` + withoutAgent + ` AS agentless
     FROM nodes n
     WHERE n.status<>'removed' AND ($3='' OR n.project_id=$3)
       AND ($1 OR n.project_id IN (SELECT id FROM visible))
     GROUP BY n.project_id
   ) n ON n.project_id=p.id`
	} else {
		columns += `,0::bigint,NULL::bigint`
	}
	if connections && hasConnections {
		columns += `,coalesce(c.id,''),coalesce(c.name,''),coalesce(c.api_url,''),coalesce(c.status,'unknown')`
		joins += `
   LEFT JOIN (
     SELECT DISTINCT ON (c.project_id) c.project_id,c.id,c.name,c.api_url,c.status
     FROM remnawave_connections c JOIN visible v ON v.id=c.project_id
     ORDER BY c.project_id,c.created_at,c.id
   ) c ON c.project_id=p.id`
	}
	rows, err := a.db.QueryContext(ctx, `WITH visible AS (
    SELECT id,name,description,created_at,updated_at FROM projects
    WHERE ($1 OR id IN (SELECT project_id FROM admin_projects WHERE admin_id=$2))
      AND ($3='' OR id=$3)
   ) SELECT `+columns+` FROM visible p `+joins+` ORDER BY p.created_at,p.id`,
		op.IsBootstrapSuperuser || op.GlobalProjects, op.ID, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]projectRow, 0)
	for rows.Next() {
		p := projectRow{Versioned: true}
		var count int64
		var agentless sql.NullInt64
		var c projects.Connection
		dest := []any{&p.ID, &p.Name, &p.Description, &p.Created, &p.Updated, &count, &agentless}
		if connections && hasConnections {
			dest = append(dest, &c.ID, &c.Name, &c.APIURL, &c.Status)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		if inventory {
			p.Nodes = &count
			if hasMode {
				p.Agentless = &agentless.Int64
			}
		}
		if c.ID != "" {
			p.Connection, p.ConnectionID = &c, c.ID
		}
		list = append(list, p)
	}
	return list, rows.Err()
}
