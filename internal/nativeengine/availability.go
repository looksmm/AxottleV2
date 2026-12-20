package nativeengine

import (
	"net/http"
	"time"

	"github.com/looksmm/AxottleV2/internal/availability"
	"github.com/looksmm/AxottleV2/internal/healthpolicy"
)

func (a *APIPlane) availabilityReport(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.view") || !(op.Can("health.view") || op.Can("health.manage") || op.Can("settings.view") || op.Can("settings.manage")) {
		writeJSON(w, 403, map[string]string{"error": "nodes and health permissions required"})
		return
	}
	pid, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	if r.Method != "GET" {
		writeJSON(w, 405, map[string]string{"error": "read only"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Axottle-Engine", "native-go")
	id := r.URL.Query().Get("node_id")
	ctx := r.Context()
	p, _, e := healthpolicy.Load(ctx, a.db)
	if e != nil {
		storageFailure(w)
		return
	}
	list, e := availability.Inventory(ctx, a.db, pid)
	if e != nil {
		storageFailure(w)
		return
	}
	now := time.Now().UTC()
	names := map[string]string{}
	for _, n := range list {
		names[n.ID] = n.Name
	}
	items := []map[string]any{}
	for _, n := range list {
		if id != "" && n.ID != id {
			continue
		}
		stale := !p.Scheduler || n.Paused || now.Sub(n.Updated) > 3*time.Minute
		item := map[string]any{"id": n.ID, "name": n.Name, "host": n.Host, "has_agent": n.Agent != "", "live": n.Live, "capable": n.Capable, "paused": n.Paused, "supported": n.Valid(), "stale": stale, "signal": n.State.Signal}
		if id != "" {
			item["ip"] = n.IP
			item["sources"] = n.State.Sources
			events, e := availability.History(ctx, a.db, pid, id)
			if e != nil {
				storageFailure(w)
				return
			}
			item["history"] = events
			daily, e := availability.Daily(ctx, a.db, pid, id, p.History)
			if e != nil {
				storageFailure(w)
				return
			}
			item["daily"] = daily
		}
		items = append(items, item)
	}
	if id != "" && len(items) == 0 {
		writeJSON(w, 404, map[string]string{"error": "unknown managed node"})
		return
	}
	writeJSON(w, 200, map[string]any{"nodes": items, "names": names, "now": now, "project": pid, "scheduler": p.Scheduler, "https": p.Front, "peers": p.Peers, "pair": p.Pair, "days": p.History, "confirm": p.Failures, "recover": p.Recoveries})
}
