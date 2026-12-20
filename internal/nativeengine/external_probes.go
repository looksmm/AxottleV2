package nativeengine

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/looksmm/AxottleV2/internal/regionprobe"
)

func (a *APIPlane) externalProbes(w http.ResponseWriter, r *http.Request) {
	op, ok := a.policyReader(w, r)
	if !ok {
		return
	}
	pid, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	manage := op.Can("settings.manage") && op.Can("nodes.view")
	if !op.Can("nodes.view") {
		writeJSON(w, 403, map[string]string{"error": "nodes.view required"})
		return
	}
	svc := regionprobe.Service{DB: a.db, Vault: a.Secrets}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPatch:
		if !manage {
			writeJSON(w, 403, map[string]string{"error": "settings.manage required"})
			return
		}
		var u regionprobe.Update
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 96<<10))
		d.DisallowUnknownFields()
		if d.Decode(&u) != nil || d.Decode(new(any)) != io.EOF {
			writeJSON(w, 400, map[string]string{"error": "invalid probe settings"})
			return
		}
		switch err := svc.Update(r.Context(), pid, op.ID, u); {
		case errors.Is(err, regionprobe.ErrConflict):
			writeJSON(w, 409, map[string]string{"error": "settings changed"})
			return
		case errors.Is(err, regionprobe.ErrInvalid):
			writeJSON(w, 400, map[string]string{"error": "invalid probe settings"})
			return
		case err != nil:
			storageFailure(w)
			return
		}
	default:
		w.Header().Set("Allow", "GET, PATCH")
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	view, e := svc.View(r.Context(), pid, manage)
	if e != nil {
		storageFailure(w)
		return
	}
	writeJSON(w, 200, view)
}
