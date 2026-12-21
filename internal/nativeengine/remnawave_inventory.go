package nativeengine

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	remnaNodes    = "/api/nodes"
	remnaSquads   = "/api/internal-squads"
	remnaProfiles = "/api/config-profiles"
	remnaInvalid  = "remnawave.invalid_response"
)

// A valid empty inventory explicitly reports no objects. A malformed item or
// incomplete page must never be treated as permission to delete the snapshot.
func fetchRemnaItems(ctx context.Context, apiURL, token, endpoint string) ([]any, string) {
	doc, status, err := fetchRemnawaveJSON(ctx, apiURL, token, endpoint)
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return nil, "remnawave.unauthorized"
	case errors.Is(err, context.DeadlineExceeded):
		return nil, "remnawave.timeout"
	case status != http.StatusOK:
		return nil, "remnawave.unavailable"
	case err != nil || doc["ok"] == false || doc["success"] == false || (doc["error"] != nil && doc["error"] != "" && doc["error"] != false):
		return nil, remnaInvalid
	}
	raw := doc["response"]
	container := doc
	if endpoint != remnaNodes {
		container, _ = raw.(map[string]any)
		if endpoint == remnaSquads {
			raw = container["internalSquads"]
		} else {
			raw = container["configProfiles"]
		}
	}
	items, valid := raw.([]any)
	if !valid || (container["total"] != nil && container["total"] != float64(len(items))) {
		return nil, remnaInvalid
	}
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		record, _ := item.(map[string]any)
		id, _ := record["uuid"].(string)
		if id == "" || strings.TrimSpace(id) != id || seen[id] {
			return nil, remnaInvalid
		}
		seen[id] = true
		if endpoint == remnaNodes {
			disabled, hasDisabled := record["isDisabled"].(bool)
			_, hasState := record["isConnected"].(bool)
			if (!hasDisabled && record["isDisabled"] != nil) || (!hasState && (!disabled || record["isConnected"] != nil)) {
				return nil, remnaInvalid
			}
		}
	}
	return items, ""
}

// Scope positive cache entries to one Core instance and the exact database
// revision. Calls sharing an in-flight read can cancel their wait independently.
type remnaListKey struct{ project, connection, revision, endpoint string }
type remnaRead struct {
	ready   chan struct{}
	items   []any
	issue   string
	expires time.Time
}
type remnaCache struct {
	mu        sync.Mutex
	lists     map[remnaListKey]*remnaRead
	snapshots map[remnaListKey]time.Time
}

func (c *remnaCache) prune(now time.Time) {
	for k, r := range c.lists {
		if !r.expires.IsZero() && !now.Before(r.expires) {
			delete(c.lists, k)
		}
	}
}

func (c *remnaCache) read(ctx context.Context, key remnaListKey, apiURL, token string, force bool) ([]any, string) {
	c.mu.Lock()
	now := time.Now()
	c.prune(now)
	if r := c.lists[key]; r != nil && (!force || r.expires.IsZero()) {
		c.mu.Unlock()
		select {
		case <-r.ready:
			return r.items, r.issue
		case <-ctx.Done():
			return nil, "remnawave.timeout"
		}
	}
	if c.lists == nil {
		c.lists = make(map[remnaListKey]*remnaRead)
	}
	r := &remnaRead{ready: make(chan struct{})}
	c.lists[key] = r
	c.mu.Unlock()

	r.items, r.issue = fetchRemnaItems(ctx, apiURL, token, key.endpoint)
	c.mu.Lock()
	if r.issue != "" || key.endpoint == remnaProfiles {
		delete(c.lists, key)
	} else {
		r.expires = time.Now().Add(30 * time.Second)
	}
	close(r.ready)
	c.mu.Unlock()
	return r.items, r.issue
}

func (c *remnaCache) startSnapshot(key remnaListKey, force bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for k, t := range c.snapshots {
		if !now.Before(t) {
			delete(c.snapshots, k)
		}
	}
	if !force && now.Before(c.snapshots[key]) {
		return false
	}
	if c.snapshots == nil {
		c.snapshots = make(map[remnaListKey]time.Time)
	}
	c.snapshots[key] = now.Add(45 * time.Second)
	return true
}

func (a *APIPlane) readRemnaItems(w http.ResponseWriter, r *http.Request, endpoint string) (string, []any, bool) {
	grants := []string{"remnawave.view", "remnawave.manage"}
	if endpoint == remnaSquads {
		grants = append(grants, "connection_units.edit")
	}
	op, ok := a.requireAny(w, r, grants...)
	if !ok {
		return "", nil, false
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return "", nil, false
	}
	connID := strings.TrimSpace(r.URL.Query().Get("connection_id"))
	id, apiURL, token, revision, err := a.remnaSnapshot(r.Context(), pid, connID)
	switch {
	case errors.Is(err, sql.ErrNoRows) && connID == "":
		w.Header().Set("X-Axottle-Engine", "native-go")
		out := map[string]any{"items": []any{}}
		switch endpoint {
		case remnaNodes:
			out["nodes"] = []any{}
		case remnaProfiles:
			out["profiles"], out["config_profiles"] = []any{}, []any{}
		case remnaSquads:
			out["squads"], out["internal_squads"] = []any{}, []any{}
		}
		writeJSON(w, 200, out)
		return "", nil, false
	case errors.Is(err, sql.ErrNoRows):
		writeJSON(w, 404, map[string]string{"error": "connection unavailable"})
		return "", nil, false
	case err != nil:
		storageFailure(w)
		return "", nil, false
	case apiURL == "" || token == "":
		writeJSON(w, 503, map[string]string{"error": "connection incomplete"})
		return "", nil, false
	}
	key := remnaListKey{pid, id, revision, endpoint}
	items, issue := a.remnawave.read(r.Context(), key, apiURL, token, false)
	var current bool
	if err := a.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM remnawave_connections
 WHERE project_id=$1 AND id=$2 AND xmin::text=$3)`, key.project, key.connection, key.revision).Scan(&current); err != nil {
		storageFailure(w)
		return "", nil, false
	}
	if !current {
		connectionChanged(w)
		return "", nil, false
	}
	if issue != "" {
		writeJSON(w, 502, map[string]string{"code": issue, "error": "Не удалось получить данные Remnawave. Проверьте подключение и повторите запрос."})
		return "", nil, false
	}
	return id, items, true
}

// A list served immediately after sync should reflect the committed inventory.
// Do not replace an independent, more recent read of the same revision.
func (c *remnaCache) remember(key remnaListKey, nodes []any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune(time.Now())
	if c.lists == nil {
		c.lists = make(map[remnaListKey]*remnaRead)
	}
	if _, exists := c.lists[key]; exists {
		return
	}
	r := &remnaRead{ready: make(chan struct{}), items: nodes, expires: time.Now().Add(30 * time.Second)}
	close(r.ready)
	c.lists[key] = r
}
