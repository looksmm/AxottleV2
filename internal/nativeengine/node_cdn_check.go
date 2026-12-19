package nativeengine

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"

	"github.com/looksmm/axottle/internal/availability"
	"github.com/looksmm/axottle/internal/flowconfig"
)

func (a *APIPlane) cdnReceipt(ctx context.Context, node string) (flowconfig.YandexOrigin, string, bool) {
	var raw []byte
	var domain, ip string
	var y flowconfig.YandexOrigin
	err := a.db.QueryRowContext(ctx, `SELECT domain_config_json->'yandex_cdn',domain,ip FROM nodes WHERE id=$1 AND status='active' AND management_mode='axottle_managed'`, node).Scan(&raw, &domain, &ip)
	valid := err == nil && json.Unmarshal(raw, &y) == nil && y.Valid(node, domain)
	return y, ip, valid
}

type cdnReport struct {
	OriginError string                       `json:"origin_error,omitempty"`
	EdgeError   string                       `json:"edge_error,omitempty"`
	ExitError   string                       `json:"exit_error,omitempty"`
	Exits       []availability.TransitResult `json:"exits"`
}

// Request bodies never select an address, port, path or source agent.
func (a *APIPlane) handleCDNCheck(w http.ResponseWriter, r *http.Request, node string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.operate") || !op.Can("nodes.view") || !op.Can("connection_units.view") {
		writeJSON(w, 403, map[string]string{"error": "Недостаточно прав для проверки CDN."})
		return
	}
	ctx := r.Context()
	project, code := a.verifyNodeAccess(ctx, op, r, node)
	if code != 200 {
		writeJSON(w, code, map[string]string{"error": "Нода недоступна."})
		return
	}
	y, ip, valid := a.cdnReceipt(ctx, node)
	if !valid {
		writeJSON(w, 409, map[string]string{"error": "Для этой ноды нет действующей настройки Yandex Cloud CDN."})
		return
	}
	var out cdnReport
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := y.CheckOrigin(ctx, node, y.Origin, ip); err != nil {
			out.OriginError = err.Error()
		}
	})
	wg.Go(func() {
		if err := y.CheckEdge(ctx, node, y.Origin); err != nil {
			out.EdgeError = err.Error()
		}
	})
	exits, err := availability.AppliedTransit(ctx, a.db, project, node)
	switch {
	case err != nil:
		out.ExitError = "Не удалось загрузить выходы применённых Flow."
	case len(exits) == 0:
		out.ExitError = "Нет опубликованных выходов с явным IPv4 или IPv6 на TCP/2053."
	default:
		worker := availability.Worker{DB: a.db}
		if a.agents != nil {
			worker.Wake = a.agents.NotifyTarget
		}
		out.Exits, err = worker.CheckTransit(ctx, project, node, exits)
		if err != nil {
			out.ExitError = err.Error()
		}
	}
	wg.Wait()
	passed := out.OriginError == "" && out.EdgeError == "" && out.ExitError == ""
	for _, exit := range out.Exits {
		passed = passed && exit.Code == "ok"
	}
	a.recordAudit(ctx, op, "node.cdn_check", "node", node, y.Origin, "Диагностика Yandex Cloud CDN", passed)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, 200, out)
}
