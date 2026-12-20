package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type rwCacheEntry struct {
	data      any
	revision  string
	expiresAt time.Time
}

var (
	rwCacheMu sync.RWMutex
	rwCache   = map[string]rwCacheEntry{}
	rwHTTP    = &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
)

func (a *APIPlane) handleRemnawaveFull(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	if !strings.HasPrefix(p, "/api/v1/remnawave/") {
		return false
	}
	switch {
	case r.Method == http.MethodGet && p == "/api/v1/remnawave/internal-squads":
		a.handleRemnawaveInternalSquads(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/remnawave/nodes":
		a.handleRemnawaveNodes(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/remnawave/config-profiles":
		a.handleRemnawaveConfigProfiles(w, r)
		return true
	case r.Method == http.MethodPost && p == "/api/v1/remnawave/test":
		a.handleRemnawaveTest(w, r, "")
		return true
	case r.Method == http.MethodPost && p == "/api/v1/remnawave/connections":
		a.handleCreateRemnawaveConnection(w, r)
		return true
	}

	if rest, ok := strings.CutPrefix(p, "/api/v1/remnawave/connections/"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) == 1 && agentIDPattern.MatchString(parts[0]) {
			if r.Method == http.MethodPatch || r.Method == http.MethodPut {
				a.handleUpdateRemnawaveConnection(w, r, parts[0])
				return true
			}
			if r.Method == http.MethodDelete {
				a.handleDeleteRemnawaveConnection(w, r, parts[0])
				return true
			}
		}
		if len(parts) == 2 && agentIDPattern.MatchString(parts[0]) {
			connID := parts[0]
			switch parts[1] {
			case "inspector":
				a.inspectConnection(w, r, connID)
				return true
			case "overview":
				if r.Method == http.MethodGet {
					a.connectionOverview(w, r, connID)
					return true
				}
			case "test":
				if r.Method == http.MethodPost {
					a.handleRemnawaveTest(w, r, connID)
					return true
				}
			case "database-setup", "metrics", "backup-profiles", "update", "diagnostics":
				return a.engineOnly(w, r)
			}
		}
	}
	if strings.HasPrefix(p, "/api/v1/remnawave/backup-profiles") || strings.HasPrefix(p, "/api/v1/remnawave/backups") || strings.HasPrefix(p, "/api/v1/remnawave/migrations") {
		return a.engineOnly(w, r)
	}
	return false
}

func (a *APIPlane) resolveRemnawaveConn(ctx context.Context, projectID, connID string) (id, apiURL, token string, err error) {
	id, apiURL, token, _, err = a.remnaSnapshot(ctx, projectID, connID)
	return
}

// A response from a slow server belongs to the exact saved credentials with
// which it started. Never write it over an edit, sync or a later test.
func (a *APIPlane) remnaSnapshot(ctx context.Context, projectID, connID string) (id, apiURL, token, revision string, err error) {
	if connID != "" && !agentIDPattern.MatchString(connID) {
		return "", "", "", "", sql.ErrNoRows
	}
	err = a.db.QueryRowContext(ctx, `SELECT id,api_url,api_token_encrypted,xmin::text
    FROM remnawave_connections WHERE project_id=$1 AND ($2='' OR id=$2)
    ORDER BY created_at,id LIMIT 1`, projectID, connID).Scan(&id, &apiURL, &token, &revision)
	if err == nil {
		token, err = a.Secrets.RemnawaveToken(ctx, id, token)
	}
	return strings.TrimSpace(id), strings.TrimRight(strings.TrimSpace(apiURL), "/"), strings.TrimSpace(token), revision, err
}

func validRemnaURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

func connectionChanged(w http.ResponseWriter) {
	writeJSON(w, 409, map[string]string{"code": "connection.changed", "error": "Подключение изменилось. Повторите проверку."})
}

func fetchRemnawaveJSON(ctx context.Context, apiURL, token, endpoint string) (map[string]any, int, error) {
	base := strings.TrimRight(strings.TrimSpace(apiURL), "/")
	if strings.HasPrefix(endpoint, "/api/") && strings.HasSuffix(base, "/api") {
		base = strings.TrimSuffix(base, "/api")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+endpoint, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "Axottle/2.0")
	req.Header.Set("Accept", "application/json")
	resp, err := rwHTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("invalid remnawave json (HTTP %d)", resp.StatusCode)
	}
	return doc, resp.StatusCode, nil
}

// Only a successfully decoded array represents a (possibly empty) inventory.
func remnaItems(w http.ResponseWriter, doc map[string]any, status int, err error, key string) ([]any, bool) {
	raw := doc["response"]
	if key != "" {
		obj, _ := raw.(map[string]any)
		raw = obj[key]
	}
	list, ok := raw.([]any)
	if err != nil || status != http.StatusOK || !ok {
		writeJSON(w, 502, map[string]string{"error": "Не удалось получить данные Remnawave. Проверьте подключение и повторите запрос."})
		return nil, false
	}
	return list, true
}

func (a *APIPlane) handleRemnawaveInternalSquads(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireAny(w, r, "remnawave.view", "remnawave.manage", "connection_units.edit")
	if !ok {
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	connParam := strings.TrimSpace(r.URL.Query().Get("connection_id"))
	connID, apiURL, token, revision, err := a.remnaSnapshot(r.Context(), pid, connParam)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		storageFailure(w)
		return
	}
	if errors.Is(err, sql.ErrNoRows) && strings.TrimSpace(r.URL.Query().Get("connection_id")) != "" {
		writeJSON(w, 404, map[string]string{"error": "connection unavailable"})
		return
	}
	if err == nil && (apiURL == "" || token == "") {
		writeJSON(w, 503, map[string]string{"error": "connection incomplete"})
		return
	}
	if err != nil {
		w.Header().Set("X-Axottle-Engine", "native-go")
		writeJSON(w, http.StatusOK, map[string]any{"internal_squads": []any{}, "squads": []any{}, "items": []any{}})
		return
	}

	cacheKey := "squads:" + connID
	rwCacheMu.RLock()
	entry, found := rwCache[cacheKey]
	rwCacheMu.RUnlock()
	if found && entry.revision == revision && time.Now().Before(entry.expiresAt) {
		w.Header().Set("X-Axottle-Engine", "native-go")
		writeJSON(w, http.StatusOK, entry.data)
		return
	}

	squads := make([]map[string]any, 0)
	doc, code, err := fetchRemnawaveJSON(r.Context(), apiURL, token, "/api/internal-squads")
	rawList, ok := remnaItems(w, doc, code, err, "internalSquads")
	if !ok {
		return
	}
	for _, item := range rawList {
		m, _ := item.(map[string]any)
		if m == nil {
			writeJSON(w, 502, map[string]string{"error": "invalid squad"})
			return
		}
		uuid := strField(m, "uuid")
		name := strField(m, "name")
		if flowconfig.ReservedSquad(name) {
			continue
		}
		inboundsCount := 0
		if inbs, ok := m["inbounds"].([]any); ok {
			inboundsCount = len(inbs)
		}
		usersCount := 0
		if info, ok := m["info"].(map[string]any); ok {
			if mc, ok := info["membersCount"].(float64); ok {
				usersCount = int(mc)
			}
		}
		sqObj := map[string]any{
			"id":             uuid,
			"uuid":           uuid,
			"name":           name,
			"connection_id":  connID,
			"inbounds_count": inboundsCount,
			"members_count":  usersCount,
			"inbounds":       m["inbounds"],
		}
		if info, ok := m["info"].(map[string]any); ok {
			sqObj["info"] = info
		}
		squads = append(squads, sqObj)
	}
	out := map[string]any{
		"connection_id":   connID,
		"internal_squads": squads,
		"squads":          squads,
		"items":           squads,
	}
	rwCacheMu.Lock()
	rwCache[cacheKey] = rwCacheEntry{revision: revision, data: out, expiresAt: time.Now().Add(30 * time.Second)}
	rwCacheMu.Unlock()

	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, out)
}

func (a *APIPlane) handleRemnawaveNodes(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireAny(w, r, "remnawave.view", "remnawave.manage")
	if !ok {
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	connID, apiURL, token, err := a.resolveRemnawaveConn(r.Context(), pid, strings.TrimSpace(r.URL.Query().Get("connection_id")))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		storageFailure(w)
		return
	}
	if errors.Is(err, sql.ErrNoRows) && strings.TrimSpace(r.URL.Query().Get("connection_id")) != "" {
		writeJSON(w, 404, map[string]string{"error": "connection unavailable"})
		return
	}
	if err == nil && (apiURL == "" || token == "") {
		writeJSON(w, 503, map[string]string{"error": "connection incomplete"})
		return
	}
	if err != nil {
		w.Header().Set("X-Axottle-Engine", "native-go")
		writeJSON(w, http.StatusOK, map[string]any{"nodes": []any{}, "items": []any{}})
		return
	}

	doc, code, err := fetchRemnawaveJSON(r.Context(), apiURL, token, "/api/nodes")
	nodes, ok := remnaItems(w, doc, code, err, "")
	if !ok {
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"connection_id": connID, "nodes": nodes, "items": nodes})
}

func (a *APIPlane) handleRemnawaveConfigProfiles(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireAny(w, r, "remnawave.view", "remnawave.manage")
	if !ok {
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	connID, apiURL, token, err := a.resolveRemnawaveConn(r.Context(), pid, strings.TrimSpace(r.URL.Query().Get("connection_id")))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		storageFailure(w)
		return
	}
	if errors.Is(err, sql.ErrNoRows) && strings.TrimSpace(r.URL.Query().Get("connection_id")) != "" {
		writeJSON(w, 404, map[string]string{"error": "connection unavailable"})
		return
	}
	if err == nil && (apiURL == "" || token == "") {
		writeJSON(w, 503, map[string]string{"error": "connection incomplete"})
		return
	}
	if err != nil {
		w.Header().Set("X-Axottle-Engine", "native-go")
		writeJSON(w, http.StatusOK, map[string]any{"config_profiles": []any{}, "profiles": []any{}, "items": []any{}})
		return
	}

	doc, code, err := fetchRemnawaveJSON(r.Context(), apiURL, token, "/api/config-profiles")
	profiles, ok := remnaItems(w, doc, code, err, "configProfiles")
	if !ok {
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"connection_id": connID, "config_profiles": profiles, "profiles": profiles, "items": profiles})
}

func (a *APIPlane) handleRemnawaveTest(w http.ResponseWriter, r *http.Request, connID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("remnawave.manage") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	pid, allowed := a.requireProject(w, r, op)
	if !allowed {
		return
	}
	var req struct {
		ConnectionID string `json:"connection_id"`
		APIURL       string `json:"api_url"`
		APIToken     string `json:"api_token"`
	}
	if r.ContentLength != 0 && decodeJSONLimit(r, &req, 16<<10) != nil || connID != "" && req.ConnectionID != "" && req.ConnectionID != connID {
		writeJSON(w, 400, map[string]string{"error": "invalid test request"})
		return
	}
	if connID == "" {
		connID = req.ConnectionID
	}
	apiURL := strings.TrimRight(strings.TrimSpace(req.APIURL), "/")
	token := strings.TrimSpace(req.APIToken)
	var revision string
	// A one-off test of unsaved settings is never evidence for a stored connection.
	if apiURL == "" && token == "" {
		var err error
		connID, apiURL, token, revision, err = a.remnaSnapshot(r.Context(), pid, connID)
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "connection not configured"})
			return
		}
	}
	if !validRemnaURL(apiURL) || token == "" {
		writeJSON(w, 400, map[string]string{"error": "Укажите адрес API и токен вместе."})
		return
	}
	doc, code, err := fetchRemnawaveJSON(r.Context(), apiURL, token, "/api/internal-squads")
	data, _ := doc["response"].(map[string]any)
	_, valid := data["internalSquads"].([]any)
	okTest := err == nil && code == http.StatusOK && valid
	if revision != "" {
		result, err := a.db.ExecContext(r.Context(), `UPDATE remnawave_connections SET status=CASE WHEN $2 THEN 'connected' ELSE 'error' END,last_test_at=now() WHERE id=$1 AND project_id=$3 AND xmin::text=$4`, connID, okTest, pid, revision)
		if err != nil {
			storageFailure(w)
			return
		}
		if n, _ := result.RowsAffected(); n != 1 {
			connectionChanged(w)
			return
		}
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	if !okTest {
		errMsg := fmt.Sprintf("HTTP %d", code)
		if code == 0 {
			errMsg = "Не удалось подключиться к Remnawave."
		} else if code == http.StatusOK {
			errMsg = "В ответе Remnawave отсутствует список сквадов."
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "status": "error", "error": errMsg})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": "connected"})
}

func (a *APIPlane) handleCreateRemnawaveConnection(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("remnawave.manage") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed || pid == "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project required"})
		return
	}
	var req struct {
		Name     string `json:"name"`
		APIURL   string `json:"api_url"`
		APIToken string `json:"api_token"`
	}
	if err := decodeJSONLimit(r, &req, 16<<10); err != nil || strings.TrimSpace(req.Name) == "" || !validRemnaURL(req.APIURL) || strings.TrimSpace(req.APIToken) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name, api_url and api_token are required"})
		return
	}
	id := "rw_" + randomHex(12)
	if a.Secrets == nil {
		writeJSON(w, 503, map[string]string{"error": "secret store unavailable"})
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "connection transaction unavailable"})
		return
	}
	defer tx.Rollback()
	ref := secretstore.RemnawaveReference(id)
	if err := a.Secrets.WithTx(tx).Put(r.Context(), ref, "remnawave-token", []byte(strings.TrimSpace(req.APIToken)), nil); err != nil {
		writeJSON(w, 500, map[string]string{"error": "credential write failed"})
		return
	}
	_, err = tx.ExecContext(r.Context(), `
		INSERT INTO remnawave_connections (id, name, api_url, api_token_encrypted, status, project_id, created_at)
		VALUES ($1, $2, $3, $4, 'pending', $5, now())`,
		id, strings.TrimSpace(req.Name), strings.TrimRight(strings.TrimSpace(req.APIURL), "/"), ref, pid,
	)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		var pg interface{ SQLState() string }
		if errors.As(err, &pg) && pg.SQLState() == "23505" {
			writeJSON(w, 409, map[string]string{"error": "В проекте уже есть подключение Remnawave."})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save connection"})
		return
	}
	a.handleGetRemnawaveConnection(w, r, id)
}

func (a *APIPlane) handleUpdateRemnawaveConnection(w http.ResponseWriter, r *http.Request, connID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("remnawave.manage") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	pid, allowed := a.requireProject(w, r, op)
	if !allowed {
		return
	}
	var req struct {
		Revision string `json:"revision"`
		Name     string `json:"name"`
		APIURL   string `json:"api_url"`
		APIToken string `json:"api_token"`
	}
	if err := decodeJSONLimit(r, &req, 16<<10); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if strings.TrimSpace(req.APIURL) != "" && !validRemnaURL(req.APIURL) {
		writeJSON(w, 400, map[string]string{"error": "invalid API URL"})
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "connection transaction unavailable"})
		return
	}
	defer tx.Rollback()
	nextURL := strings.TrimRight(strings.TrimSpace(req.APIURL), "/")
	if nextURL != "" && strings.TrimSpace(req.APIToken) == "" {
		var current string
		err = tx.QueryRowContext(r.Context(), `SELECT api_url FROM remnawave_connections WHERE id=$1 AND project_id=$2 FOR UPDATE`, connID, pid).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, 404, map[string]string{"error": "connection unavailable"})
			return
		}
		if err != nil {
			storageFailure(w)
			return
		}
		if strings.TrimRight(current, "/") != nextURL {
			writeJSON(w, 400, map[string]string{"error": "При смене адреса укажите новый токен."})
			return
		}
	}
	ref := ""
	if strings.TrimSpace(req.APIToken) != "" {
		ref = secretstore.RemnawaveReference(connID)
	}
	res, err := tx.ExecContext(r.Context(), `
		UPDATE remnawave_connections
		SET name = CASE WHEN $2 <> '' THEN $2 ELSE name END,
		    api_url = CASE WHEN $3 <> '' THEN $3 ELSE api_url END,
		    api_token_encrypted = CASE WHEN $4 <> '' THEN $4 ELSE api_token_encrypted END,
            status = CASE WHEN ($3<>'' AND $3<>api_url) OR $4<>'' THEN 'pending' ELSE status END,
            last_test_at = CASE WHEN ($3<>'' AND $3<>api_url) OR $4<>'' THEN NULL ELSE last_test_at END,
            last_sync_at = CASE WHEN ($3<>'' AND $3<>api_url) OR $4<>'' THEN NULL ELSE last_sync_at END
		WHERE id = $1 AND project_id = $5 AND ($6='' OR xmin::text=$6)`,
		connID, strings.TrimSpace(req.Name), strings.TrimRight(strings.TrimSpace(req.APIURL), "/"), ref, pid, req.Revision,
	)
	if err == nil {
		if n, _ := res.RowsAffected(); n == 0 {
			err = sql.ErrNoRows
		}
	}
	if errors.Is(err, sql.ErrNoRows) && req.Revision != "" {
		connectionChanged(w)
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "connection not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "update failed"})
		return
	}
	if ref != "" {
		if a.Secrets == nil {
			writeJSON(w, 503, map[string]string{"error": "secret store unavailable"})
			return
		}
		if err := a.Secrets.WithTx(tx).Put(r.Context(), ref, "remnawave-token", []byte(strings.TrimSpace(req.APIToken)), nil); err != nil {
			writeJSON(w, 500, map[string]string{"error": "credential write failed"})
			return
		}
	}
	if err := tx.Commit(); err != nil {
		writeJSON(w, 500, map[string]string{"error": "connection commit failed"})
		return
	}
	a.handleGetRemnawaveConnection(w, r, connID)
}

func (a *APIPlane) handleDeleteRemnawaveConnection(w http.ResponseWriter, r *http.Request, connID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("remnawave.manage") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	pid, allowed := a.requireProject(w, r, op)
	if !allowed {
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "connection transaction unavailable"})
		return
	}
	defer tx.Rollback()
	var revision string
	ctx := r.Context()
	err = tx.QueryRowContext(ctx, `SELECT xmin::text FROM remnawave_connections WHERE id=$1 AND project_id=$2 FOR UPDATE`, connID, pid).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "connection unavailable"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	if revision != r.URL.Query().Get("revision") {
		connectionChanged(w)
		return
	}
	bound, err := connectionUses(ctx, tx, connID, pid)
	if err != nil {
		storageFailure(w)
		return
	}
	if bound != (connectionCounts{}) {
		writeJSON(w, 409, map[string]string{"code": "connection.in_use", "error": "Подключение используется. Проверьте связи и обновите список."})
		return
	}
	res, err := tx.ExecContext(r.Context(), `DELETE FROM remnawave_connections WHERE id = $1 AND project_id=$2`, connID, pid)
	if err == nil {
		if n, _ := res.RowsAffected(); n == 0 {
			writeJSON(w, 404, map[string]string{"error": "connection not found"})
			return
		}
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "delete failed"})
		return
	}
	if _, err := tx.ExecContext(r.Context(), "DELETE FROM secrets WHERE id=$1 AND kind='remnawave-token'", secretstore.RemnawaveReference(connID)); err != nil {
		writeJSON(w, 500, map[string]string{"error": "credential delete failed"})
		return
	}
	if err := tx.Commit(); err != nil {
		writeJSON(w, 500, map[string]string{"error": "connection commit failed"})
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": connID})
}
