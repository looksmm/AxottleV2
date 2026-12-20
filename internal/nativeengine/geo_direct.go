package nativeengine

import (
	"net/http"

	"github.com/looksmm/AxottleV2/internal/geoassets"
)

func (a *APIPlane) handleGeoDirect(w http.ResponseWriter, r *http.Request, action string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	project := r.Header.Get("X-Axottle-Project")
	if project == "" || !op.allowsResource(r, project) {
		writeJSON(w, 403, map[string]string{"error": "Выберите доступный проект."})
		return
	}
	geoassets.Serve(w, r, a.db, project, op.ID, action, op.Can, &geoassets.Routing{Secrets: a.Secrets, Resolve: a.resolveRemnawaveConn})
}
