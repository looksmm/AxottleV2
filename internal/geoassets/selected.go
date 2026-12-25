package geoassets

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strings"
	"time"
)

type templateDiff struct {
	Flow    string `json:"flow"`
	Name    string `json:"name"`
	Binding string `json:"binding"`
	Before  string `json:"before"`
	After   string `json:"after"`
}

// Refresh a subset from the stored Default policy. The request cannot
// supply a new policy, a host binding or arbitrary template contents.
func (r *Routing) syncSelected(w http.ResponseWriter, req *http.Request, db *sql.DB, project string) {
	if req.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Action   string   `json:"action"`
		Version  int64    `json:"version"`
		Flows    []string `json:"flows"`
		Revision string   `json:"revision"`
	}
	if !decode(w, req, &in) {
		return
	}
	if (in.Action != "preview" && in.Action != "sync") || len(in.Flows) == 0 || len(in.Flows) > 512 {
		problem(w, 400, "Выберите Flow для проверки или синхронизации.")
		return
	}
	slices.Sort(in.Flows)
	for i, id := range in.Flows {
		if !resourceID.MatchString(id) || i > 0 && id == in.Flows[i-1] {
			problem(w, 400, "Проверьте список Flow.")
			return
		}
	}
	ctx, cancel := context.WithTimeout(req.Context(), 3*time.Minute)
	defer cancel()
	if r == nil || r.Resolve == nil || ensure(ctx, db) != nil {
		unavailable(w)
		return
	}
	tx, err := templateLock(ctx, db, project)
	if err != nil {
		problem(w, 409, err.Error())
		return
	}
	defer tx.Rollback()
	s, err := read(ctx, tx, project)
	if err != nil {
		unavailable(w)
		return
	}
	if s.Version != in.Version || s.Release == nil || !s.Policy.Default {
		conflict(w)
		return
	}
	for _, id := range in.Flows {
		if !s.AllFlows && !slices.Contains(s.Flows, id) {
			problem(w, 409, "Политика не назначена выбранному Flow.")
			return
		}
	}
	plan, err := r.templatePlan(ctx, tx, s, in.Flows)
	if err != nil {
		problem(w, 409, err.Error())
		return
	}
	if len(plan) == 0 {
		conflict(w)
		return
	}
	slices.SortFunc(plan, func(a, b templateUpdate) int { return strings.Compare(a.binding, b.binding) })
	var diffs []templateDiff
	for _, u := range plan {
		diffs = append(diffs, templateDiff{u.flow, u.name, digest([]string{u.id, u.binding}), digest(u.before), digest(u.after)})
	}
	revision := digest([]any{project, s.Version, diffs})
	if in.Action == "sync" {
		if in.Revision != revision {
			conflict(w)
			return
		}
		if err := applyTemplates(ctx, plan); err != nil {
			problem(w, 409, err.Error())
			return
		}
	}
	// A partial sync must never certify the entire project.
	send(w, 200, object{"revision": revision, "templates": diffs, "version": s.Version})
}
