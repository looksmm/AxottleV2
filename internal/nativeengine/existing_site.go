package nativeengine

import (
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var managedNginxSite = regexp.MustCompile("^/etc/nginx/conf[.]d/axottle-decoy-domain-[a-z0-9-]+[.]conf$")

type existingSite struct {
	Service string `json:"service"`
	Path    string `json:"path"`
	Label   string `json:"label"`
}

// The agent checks ownership of managed virtual hosts and runs the service's
// syntax check. Never expose the configuration contents through the site API.
func (a *APIPlane) handleExistingSite(w http.ResponseWriter, r *http.Request, node string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.operate") || !op.Can("selfsteal.manage") {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return
	}
	project, code := a.verifyNodeAccess(r.Context(), op, r, node)
	if code != 200 {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	ctx := r.Context()
	var current, requested existingSite
	var prev string
	err := a.db.QueryRowContext(ctx, `SELECT service,path,label,revision FROM node_existing_selfsteal WHERE node_id=$1`, node).Scan(&current.Service, &current.Path, &current.Label, &prev)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		storageFailure(w)
		return
	}
	inspect := r.Method == http.MethodPost
	if !inspect || r.ContentLength != 0 {
		if decodeJSONLimit(r, &requested, 16<<10) != nil {
			writeJSON(w, 400, map[string]string{"error": "invalid body"})
			return
		}
	}
	if inspect && requested.Service == "" && requested.Path == "" {
		requested = current
	}
	svc, path := requested.Service, requested.Path
	if !(svc == "nginx.service" && (path == "/etc/nginx/nginx.conf" || managedNginxSite.MatchString(path)) || svc == "caddy.service" && path == "/etc/caddy/Caddyfile") || len(requested.Label) > 256 {
		writeJSON(w, 400, map[string]string{"error": "Выберите конфигурацию Nginx или Caddy на ноде."})
		return
	}
	var online bool
	if err = a.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM agents WHERE node_id=$1 AND status='online')`, node).Scan(&online); err != nil {
		storageFailure(w)
		return
	}
	if !online {
		writeJSON(w, 503, map[string]string{"error": "Для проверки сайта нужен подключённый агент."})
		return
	}
	_, result, _, err := a.runAgentTaskSync(ctx, node, "webserver.config", map[string]string{"action": "inspect", "service": svc, "path": path}, op.Username, 25*time.Second)
	digest := strField(result, "revision")
	hash, de := hex.DecodeString(digest)
	valid, reported := result["valid"].(bool)
	if err != nil || !reported || strField(result, "service") != svc || strField(result, "path") != path || valid && (de != nil || len(hash) != 32) {
		writeJSON(w, 502, map[string]string{"error": "Агент не подтвердил результат проверки конфигурации."})
		return
	}
	msg := ""
	if !valid {
		msg = "Агент не подтвердил наличие и корректность файла конфигурации."
	}
	if inspect && (current.Service != svc || current.Path != path) {
		writeJSON(w, 200, map[string]any{"valid": valid, "service": svc, "path": path, "revision": digest, "check_error": msg})
		return
	}
	if !valid && !inspect {
		writeJSON(w, 422, map[string]string{"error": msg})
		return
	}
	if inspect {
		requested.Label = current.Label
	}
	// A late reply must never recreate a removed binding or overwrite a newer one.
	var change sql.Result
	if prev == "" {
		change, err = a.db.ExecContext(ctx, `INSERT INTO node_existing_selfsteal(node_id,service,path,label,revision,checked_revision,valid,check_error,checked_at)
 SELECT id,$2,$3,$4,$5,$6,$7,$8,now() FROM nodes WHERE id=$1 AND project_id=$9 AND status<>'removed' ON CONFLICT(node_id) DO NOTHING`, node, svc, path, strings.TrimSpace(requested.Label), randomHex(8), digest, valid, msg, project)
	} else {
		change, err = a.db.ExecContext(ctx, `UPDATE node_existing_selfsteal SET service=$2,path=$3,label=$4,revision=$5,checked_revision=$6,valid=$7,check_error=$8,checked_at=now()
 WHERE node_id=$1 AND revision=$9 AND EXISTS(SELECT FROM nodes WHERE id=$1 AND project_id=$10 AND status<>'removed')`, node, svc, path, strings.TrimSpace(requested.Label), randomHex(8), digest, valid, msg, prev, project)
	}
	if err != nil {
		storageFailure(w)
		return
	}
	if n, e := change.RowsAffected(); e != nil || n != 1 {
		writeJSON(w, 409, map[string]string{"error": "Привязка сайта изменилась. Обновите данные ноды."})
		return
	}
	a.handleGetNodeExistingSelfsteal(w, r, node)
}
