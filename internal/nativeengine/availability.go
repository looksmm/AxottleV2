package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/looksmm/AxottleV2-sdk/availability"
	"github.com/looksmm/AxottleV2-sdk/healthpolicy"
)

// Read historical, independent observations on explicit detail requests.
// Do not add these nodes to the scheduler's inventory or resume peer jobs.
func (a *APIPlane) independentAvailability(ctx context.Context, pid, id string) (availability.Node, error) {
	var n availability.Node
	var raw []byte
	var relay bool
	err := a.db.QueryRowContext(ctx, `SELECT n.id,n.name,coalesce(n.ip::text,''),
		lower(trim(trailing '.' from coalesce(n.domain,''))), n.node_type='relay',
		EXISTS(SELECT FROM node_suppressions su WHERE su.node_id=n.id AND su.state='active' AND su.revoked_at IS NULL
			AND (su.expires_at IS NULL OR su.expires_at>now()) AND su.suppress_health),
		coalesce(s.value_json,'{}'),coalesce(s.updated_at,'epoch')
		FROM nodes n LEFT JOIN system_settings s ON s.key='availability.v1.'||n.id
		WHERE n.id=$1 AND n.project_id=$2 AND n.status='active' AND n.management_mode='agentless'`,
		id, pid).Scan(&n.ID, &n.Name, &n.IP, &n.Host, &relay, &n.Paused, &raw, &n.Updated)
	if err != nil {
		return n, err
	}
	var saved availability.State
	n.State.Sources = map[string]availability.Reading{}
	n.State.Signal.Status = "unknown"
	if json.Unmarshal(raw, &saved) == nil && saved.Project == pid && saved.Target == n.Target {
		for key, r := range saved.Sources {
			if key == "xray" || (key == "core" && !relay && saved.Relay == nil) {
				if time.Since(time.Unix(r.At, 0)) > 3*time.Minute {
					r.Stale = true
				}
				n.State.Sources[key] = r
			}
		}
	}
	return n, nil
}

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
	independent := false
	if id != "" && !slices.ContainsFunc(list, func(n availability.Node) bool { return n.ID == id }) {
		n, err := a.independentAvailability(ctx, pid, id)
		if err == nil {
			list = append(list, n)
			independent = true
		} else if !errors.Is(err, sql.ErrNoRows) {
			storageFailure(w)
			return
		}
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
			if independent {
				events = slices.DeleteFunc(events, func(e availability.Event) bool { return e.Source != "xray" && e.Source != "core" })
			}
			item["history"] = events
			daily, e := availability.Daily(ctx, a.db, pid, id, p.History)
			if e != nil {
				storageFailure(w)
				return
			}
			if independent {
				daily = slices.DeleteFunc(daily, func(b availability.Bucket) bool { return b.Source != "xray" && b.Source != "core" })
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
