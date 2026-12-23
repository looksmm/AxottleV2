package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/availabilitystore"
	"github.com/looksmm/AxottleV2-engine/runtime/healthstore"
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
	if relay {
		// This is a former bridge. Its old listener is not an HTTPS target.
		n.Relay = &availability.RelayCheck{}
	}
	var saved availability.State
	n.State.Sources = map[string]availability.Reading{}
	n.State.Signal.Status = "unknown"
	if json.Unmarshal(raw, &saved) == nil && saved.Project == pid && saved.Target == n.Target {
		for key, r := range saved.Sources {
			if key == "xray" || (key == "core" && !relay && saved.Relay == nil && !strings.HasPrefix(r.Revision, "relay:")) {
				n.State.Sources[key] = r
			}
		}
	} else {
		n.Updated = time.Time{}
	}
	return n, nil
}

// Report eligible sources, not the current worker batch. The worker rotates
// batches and skips recently checked targets. Only the target needs a valid
// public endpoint. A source may have no public domain of its own.
func availabilityPeerIDs(n availability.Node, list []availability.Node, p healthpolicy.Policy, independent bool) []string {
	ids := []string{}
	if independent || !p.Scheduler || !p.Peers || n.Paused || n.Relay != nil || !n.Valid() {
		return ids
	}
	for _, peer := range list {
		if !peer.Paused && peer.Relay == nil && peer.Agent != "" && peer.Live && peer.Capable &&
			peer.ID != n.ID && peer.IP != n.IP {
			ids = append(ids, peer.ID)
		}
	}
	return ids
}

type pathCount struct {
	OK    int `json:"ok"`
	Total int `json:"total"`
}

// The list needs the outcome of the other checks to put an alarm in
// context. Keep it bounded per target, with no history, IPs or probe details.
type pathCounts struct {
	Core    pathCount `json:"core"`
	Peers   pathCount `json:"peers"`
	Xray    pathCount `json:"xray"`
	Expires time.Time `json:"expires_at"`
}

func (c *pathCounts) add(key string, r availability.Reading, until time.Time) {
	if r.Stale || r.Total <= 0 || r.Code == "" || r.Code == "unknown" || r.Code == "unsupported" ||
		r.OK == r.Total && (r.Code != "ok" || r.HTTP >= 500) {
		return
	}
	switch key {
	case "core":
		c.Core = pathCount{r.OK, r.Total}
	case "xray":
		c.Xray = pathCount{r.OK, r.Total}
	default:
		// Count distinct origin nodes, not attempts or configured peers.
		c.Peers.Total++
		if r.OK == r.Total {
			c.Peers.OK++
		}
	}
	c.limit(until)
}

func (c *pathCounts) limit(until time.Time) {
	if c.Expires.IsZero() || until.Before(c.Expires) {
		c.Expires = until
	}
}

// Only downgrade path-specific transport failures in the operator view.
// The worker retains each alarm, its confirmation counters and its history.
// One fresh, independently successful HTTPS path must corroborate reachability.
func partialRoutes(n availability.Node, state availability.State, p healthpolicy.Policy, expires time.Time) ([]string, time.Time) {
	var paths []string
	var reachableUntil time.Time
	for key, r := range state.Sources {
		if state.Signal.StatisticsOnly(key) || r.Stale || r.Total == 0 {
			continue
		}
		if key == n.ID {
			return nil, expires
		}
		if r.Alarm || r.Failed > 0 || r.OK < r.Total {
			if key == "core" || key == "xray" || r.Total != 1 {
				return nil, expires
			}
			recovering := r.Alarm && r.Passed > 0 && r.OK == 1 && r.Code == "ok" && r.HTTP >= 200 && r.HTTP < 500
			if !recovering && !(r.OK == 0 && (r.Code == "tcp" || r.Code == "tls_timeout")) {
				return nil, expires
			}
			paths = append(paths, key)
			continue
		}
		if key != "xray" && r.Code == "ok" && r.HTTP >= 200 && r.HTTP < 500 && r.OK == 1 && r.Total == 1 {
			if until := time.Unix(r.At+availability.SourceTTL(key, p)+1, 0).UTC(); until.After(reachableUntil) {
				reachableUntil = until
			}
		}
	}
	if len(paths) == 0 || reachableUntil.IsZero() {
		return nil, expires
	}
	slices.Sort(paths)
	if reachableUntil.Before(expires) {
		expires = reachableUntil
	}
	return paths, expires
}

func availabilityView(n availability.Node, p healthpolicy.Policy, now time.Time, peers map[string]string, independent, detail bool) map[string]any {
	mode := "axottle_managed"
	supported := n.Valid()
	var relay map[string]int
	if independent {
		mode = "agentless"
	} else if n.Relay != nil {
		relay = map[string]int{}
		if supported {
			relay["port"] = n.Relay.Port
		}
	}
	var updated *time.Time
	if n.Updated.Unix() > 0 {
		updated = &n.Updated
	}
	stale := !p.Scheduler || n.Paused || updated == nil || now.Sub(n.Updated) > 3*time.Minute || n.Updated.After(now.Add(time.Minute))
	// Re-evaluate the saved state without advancing counters or trusting a
	// cached alarm from a former source, another role or an expired sample.
	state := n.State
	state.Sources = maps.Clone(state.Sources)
	if independent || n.Relay != nil || n.Paused {
		peers = nil
	}
	if n.Relay != nil && !supported {
		delete(state.Sources, "core")
	}
	// Independent snapshots stop receiving worker updates. Keep the existing
	// three-minute ceiling even when a longer per-probe TTL would apply.
	archived := map[string]availability.Reading{}
	for key, r := range state.Sources {
		if r.Total < 0 || r.OK < 0 || r.OK > r.Total {
			delete(state.Sources, key)
		} else if independent && (r.Stale || now.Sub(time.Unix(r.At, 0)) > 3*time.Minute || key == "core" && !p.Front) {
			r.Stale = true
			archived[key] = r
			delete(state.Sources, key)
		}
	}
	state.RefreshReadings(now, p, peers)
	maps.Copy(state.Sources, archived)
	if n.Relay != nil && n.Relay.SNI != "" {
		state.Signal.Title = strings.Replace(state.Signal.Title, " через "+n.Relay.SNI, "", 1)
	}
	incidents, recovering := []string{}, []string{}
	var counts pathCounts
	expires := n.Updated.Add(3 * time.Minute)
	if stale {
		state.Signal = availability.Signal{Status: "unknown", Statistics: state.Signal.Statistics}
		if stats := state.Signal.Statistics; stats != nil {
			stats.OK, stats.Total = 0, 0
		}
	}
	for key, r := range state.Sources {
		if stale {
			r.Stale = true
			state.Sources[key] = r
		}
		if state.Signal.StatisticsOnly(key) {
			// Retire the displayed counts at the next sample expiry. Optional
			// samples never shorten the lifetime of the health verdict.
			if !detail && !r.Stale && r.Total > 0 && supported {
				counts.limit(time.Unix(r.At+availability.SourceTTL(key, p)+1, 0).UTC())
			}
			continue
		}
		// Older snapshots can contain a failed sample without confirmation
		// counters. A read cannot confirm an incident or count another try.
		if !r.Stale && r.OK < r.Total && state.Signal.Status == "ok" {
			state.Signal.Status = "pending"
		}
		if !r.Stale && r.Total > 0 {
			// SDK observations remain valid through the final whole second.
			until := time.Unix(r.At+availability.SourceTTL(key, p)+1, 0).UTC()
			if (r.Alarm || r.Failed > 0 || r.OK < r.Total) && until.Before(expires) {
				expires = until
			}
			if !detail && !independent && key != n.ID && (key == "xray" || supported) {
				counts.add(key, r, until)
			}
		}
		if !r.Stale && r.Total > 0 && r.Alarm {
			if r.Passed > 0 && r.OK == r.Total && r.Code == "ok" {
				recovering = append(recovering, key)
			}
			incidents = append(incidents, key)
			if independent && r.At < state.Signal.Since {
				state.Signal.Since = r.At
			}
		}
	}
	var partial []string
	if !stale && supported && !independent && n.Relay == nil && (state.Signal.Status == "incident" || state.Signal.Status == "pending") {
		partial, expires = partialRoutes(n, state, p, expires)
		if len(partial) != 0 {
			state.Signal.Status = "partial"
			state.Signal.Title = "Часть маршрутов требует проверки"
			incidents, recovering = []string{}, []string{}
		}
	}
	slices.Sort(incidents)
	slices.Sort(recovering)
	// List responses carry bounded counts. Source IDs belong to the detail view.
	if !detail && state.Signal.Statistics != nil {
		state.Signal.Statistics.Sources = nil
	}
	item := map[string]any{
		"id": n.ID, "name": n.Name, "host": n.Host, "management_mode": mode, "relay": relay,
		"has_agent": n.Agent != "", "live": n.Live, "capable": n.Capable, "paused": n.Paused,
		"supported": supported, "stale": stale, "updated_at": updated, "signal": state.Signal,
		"incident_sources": incidents, "recovering_sources": recovering, "heartbeat_at": n.HeartbeatAt,
	}
	if !stale {
		if len(partial) != 0 {
			item["partial_sources"] = partial
		}
		item["expires_at"] = expires
		if !counts.Expires.IsZero() {
			if expires.Before(counts.Expires) {
				counts.Expires = expires
			}
			item["path_counts"] = counts
		}
	}
	if detail {
		item["ip"] = n.IP
		item["sources"] = state.Sources
	}
	return item
}

// Exclude old peer and relay samples before the 400-event limit and before
// aggregation. Otherwise a busy agent can hide every independent sample.
func (a *APIPlane) independentHistory(ctx context.Context, pid string, n availability.Node, days int) ([]availability.Event, []availability.Bucket, error) {
	const paths = ` FROM axottle_path_history WHERE project_id=$1 AND node_id=$2
		AND (source='xray' OR (source='core' AND $3 AND coalesce(reading->>'revision','') NOT LIKE 'relay:%')) `
	events := []availability.Event{}
	daily := []availability.Bucket{}
	rows, err := a.db.QueryContext(ctx, `SELECT source,reading`+paths+`ORDER BY ts DESC,source LIMIT 400`, pid, n.ID, n.Relay == nil)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var event availability.Event
		var raw []byte
		if rows.Scan(&event.Source, &raw) != nil || json.Unmarshal(raw, &event.Reading) != nil {
			return nil, nil, errors.New("invalid independent history")
		}
		events = append(events, event)
	}
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	rows, err = a.db.QueryContext(ctx, `SELECT ts/86400,source,sum((reading->>'ok')::int),sum((reading->>'total')::int)`+paths+
		`AND ts>=(extract(epoch from now())::bigint/86400-$4::bigint+1)*86400 GROUP BY 1,2 ORDER BY 1,2`,
		pid, n.ID, n.Relay == nil, days)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var bucket availability.Bucket
		if err = rows.Scan(&bucket.Day, &bucket.Source, &bucket.OK, &bucket.Total); err != nil {
			return nil, nil, err
		}
		daily = append(daily, bucket)
	}
	return events, daily, rows.Err()
}

func (a *APIPlane) availabilityReport(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !canViewAvailability(op) {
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
	p, _, e := healthstore.Load(ctx, a.db)
	if e != nil {
		storageFailure(w)
		return
	}
	list, e := availabilitystore.InventoryForReport(ctx, a.db, pid, id)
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
	peers := map[string]string{}
	for _, n := range list {
		names[n.ID] = n.Name
		if !n.Paused && n.Relay == nil && !(independent && n.ID == id) {
			peers[n.ID] = n.Name
		}
	}
	items := []map[string]any{}
	for _, n := range list {
		if id != "" && n.ID != id {
			continue
		}
		item := availabilityView(n, p, now, peers, independent, id != "")
		if id != "" {
			item["peer_ids"] = availabilityPeerIDs(n, list, p, independent)
			var events []availability.Event
			var daily []availability.Bucket
			if independent {
				events, daily, e = a.independentHistory(ctx, pid, n, p.History)
			} else {
				events, e = availabilitystore.History(ctx, a.db, pid, id)
				if e == nil {
					daily, e = availabilitystore.Daily(ctx, a.db, pid, id, p.History)
				}
			}
			if e != nil {
				storageFailure(w)
				return
			}
			item["history"] = events
			item["daily"] = daily
		}
		items = append(items, item)
	}
	if id != "" && len(items) == 0 {
		writeJSON(w, 404, map[string]string{"error": "unknown managed node"})
		return
	}
	writeJSON(w, 200, map[string]any{"nodes": items, "names": names, "now": now, "project": pid, "scheduler": p.Scheduler, "https": p.Front, "peers": p.Peers, "pair": p.Pair, "days": p.History, "confirm": p.Failures, "recover": p.Recoveries, "source_ttl": map[string]int64{
		"core": availability.SourceTTL("core", p), "xray": availability.SourceTTL("xray", p), "peers": availability.SourceTTL("peers", p)}})
}

func canViewAvailability(op *Operator) bool {
	return op.Can("nodes.view") && (op.Can("health.view") || op.Can("health.manage") || op.Can("settings.view") || op.Can("settings.manage"))
}

// The directory uses the same validated observations as the availability tab.
// Only attach actionable summaries. Optional health data never blocks access
// to the directory and is not fetched for users without health permissions.
func (a *APIPlane) directoryAvailability(ctx context.Context, pid string, op *Operator, items []map[string]any) {
	if len(items) == 0 || !canViewAvailability(op) {
		return
	}
	p, _, err := healthstore.Load(ctx, a.db)
	if err != nil || !p.Scheduler {
		return
	}
	list, err := availabilitystore.Inventory(ctx, a.db, pid)
	if err != nil {
		return
	}
	peers := make(map[string]string, len(list))
	byID := make(map[string]map[string]any, len(items))
	for _, item := range items {
		if id, ok := item["id"].(string); ok && item["management_mode"] == "axottle_managed" {
			byID[id] = item
		}
	}
	for _, n := range list {
		if !n.Paused && n.Relay == nil {
			peers[n.ID] = n.Name
		}
	}
	now := time.Now().UTC()
	for _, n := range list {
		item := byID[n.ID]
		if item == nil || n.Paused || n.Updated.IsZero() {
			continue
		}
		v := availabilityView(n, p, now, peers, false, false)
		status := v["signal"].(availability.Signal).Status
		if status != "incident" && status != "pending" {
			continue
		}
		if alarms := len(v["incident_sources"].([]string)); alarms > 0 && alarms == len(v["recovering_sources"].([]string)) {
			status = "recovering"
		}
		item["availability"] = map[string]any{"status": status, "updated_at": v["updated_at"], "expires_at": v["expires_at"]}
	}
}
