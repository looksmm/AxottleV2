package nativeengine

import (
	"net/http"
	"strings"
)

func (a *APIPlane) handleStatusPage(w http.ResponseWriter, r *http.Request, action string) {
	w.Header().Set("Cache-Control", "private, no-store")
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("statuspage.view") {
		writeJSON(w, 403, map[string]string{"error": "Недостаточно прав для просмотра Statuspage."})
		return
	}
	if rest, ok := strings.CutPrefix(action, "preview/"); ok {
		id, path, found := strings.Cut(rest, "/")
		if !found || !agentIDPattern.MatchString(id) || !op.allowsResource(r, id) {
			http.NotFound(w, r)
			return
		}
		a.StatusPages.Preview(w, r, id, path)
		return
	}
	pid := r.Header.Get("X-Axottle-Project")
	if pid == "" || !op.allowsResource(r, pid) {
		writeJSON(w, 403, map[string]string{"error": "Выберите доступный проект."})
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	a.StatusPages.Manage(w, r, pid, op.ID, action, op.Can)
}
