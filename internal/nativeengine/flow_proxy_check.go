package nativeengine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/looksmm/AxottleV2/internal/flowconfig"
)

// Test only a saved, project-owned proxy against a fixed HTTPS endpoint.
// Resolve once and connect to the vetted IP, including for SOCKS.
func (a *APIPlane) checkParkProxy(w http.ResponseWriter, r *http.Request, op *Operator, project, id string) {
	if !op.Can("nodes.operate") {
		writeJSON(w, 403, map[string]string{"error": "nodes.operate required"})
		return
	}
	var input struct {
		Node string `json:"node_id"`
	}
	if decodeJSONLimit(r, &input, 1024) != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid check"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	var p flowconfig.Proxy
	if a.db.QueryRowContext(ctx, `SELECT address,port,proxy_type,coalesce(credential_secret_id,''),extract(epoch from updated_at)::text FROM proxy_park_items WHERE id=$1 AND project_id=$2 AND archived_at IS NULL AND enabled`, id, project).Scan(&p.Address, &p.Port, &p.Type, &p.Secret, &p.Version) != nil {
		http.NotFound(w, r)
		return
	}
	if p.Type != "socks" && p.Type != "http" || !flowconfig.Endpoint(p.Address, p.Port) {
		writeJSON(w, 400, map[string]string{"error": "Проверьте адрес прокси."})
		return
	}
	proxy := url.URL{Scheme: p.Type, Host: net.JoinHostPort(p.Address, strconv.Itoa(p.Port))}
	if proxy.Scheme == "socks" {
		proxy.Scheme = "socks5"
	}
	if p.Secret != "" {
		if a.Secrets == nil || p.Secret != "flow-proxy:"+project+":"+id {
			storageFailure(w)
			return
		}
		raw, meta, e := a.Secrets.Get(ctx, p.Secret)
		var pair map[string]string
		if e != nil || meta["project"] != project || meta["item"] != id || json.Unmarshal(raw, &pair) != nil || pair["user"] == "" || pair["pass"] == "" {
			storageFailure(w)
			return
		}
		proxy.User = url.UserPassword(pair["user"], pair["pass"])
	}
	tr := &http.Transport{Proxy: http.ProxyURL(&proxy), DisableKeepAlives: true, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != proxy.Host {
			return nil, errors.New("unexpected proxy address")
		}
		ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", p.Address)
		if e != nil {
			return nil, e
		}
		d := net.Dialer{Timeout: 4 * time.Second}
		for _, ip := range ips {
			if !flowconfig.Endpoint(ip.String(), p.Port) {
				continue
			}
			conn, e := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), strconv.Itoa(p.Port)))
			if e == nil {
				return conn, nil
			}
		}
		return nil, errors.New("no public address")
	}}
	client := http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://www.gstatic.com/generate_204", nil)
	start := time.Now()
	res, e := client.Do(req)
	ok := e == nil && res.StatusCode == 204
	if res != nil {
		res.Body.Close()
	}
	panel := map[string]any{"ok": ok}
	status := "unhealthy"
	var ms any
	if ok {
		status = "healthy"
		ms = time.Since(start).Milliseconds()
		panel["latency_ms"] = ms
	} else {
		panel["error"] = "Проверка HTTPS через прокси не прошла."
	}
	resultRow, err := a.db.ExecContext(r.Context(), `UPDATE proxy_park_items SET health_status=$3,latency_ms=$4,last_checked_at=now(),last_error=CASE WHEN $3='healthy' THEN '' ELSE 'Проверка HTTPS через прокси не прошла.' END WHERE project_id=$1 AND id=$2 AND enabled AND archived_at IS NULL AND extract(epoch from updated_at)::text=$5`, project, id, status, ms, p.Version)
	if err != nil {
		storageFailure(w)
		return
	}
	if n, err := resultRow.RowsAffected(); err != nil || n != 1 {
		writeJSON(w, 409, map[string]string{"error": "Прокси изменён во время проверки. Повторите проверку."})
		return
	}
	result := map[string]any{"panel": panel}
	if input.Node != "" {
		result["node"] = map[string]any{"skipped": true, "error": "Агент не поддерживает проверку внешнего прокси. Выполнена проверка с панели."}
	}
	writeJSON(w, 200, result)
}
