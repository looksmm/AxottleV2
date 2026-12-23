package nativeengine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/looksmm/AxottleV2-engine/runtime/availabilitystore"
	"github.com/looksmm/AxottleV2-sdk/availability"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2-sdk/selfsteal"
	"golang.org/x/net/html"
)

func (a *APIPlane) cdnReceipt(ctx context.Context, node string) (flowconfig.YandexOrigin, string, bool) {
	var raw []byte
	var domain, ip string
	var y flowconfig.YandexOrigin
	err := a.db.QueryRowContext(ctx, `SELECT domain_config_json->'yandex_cdn',domain,ip FROM nodes WHERE id=$1 AND status='active' AND management_mode='axottle_managed'`, node).Scan(&raw, &domain, &ip)
	valid := err == nil && json.Unmarshal(raw, &y) == nil && y.Valid(node, domain)
	return y, ip, valid
}

type pageReport struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

// Fingerprint the visible copy and title of our four single-page templates.
// Comments, attribute order, styles and whitespace can all change at the CDN.
func siteIdentity(page []byte) string {
	doc, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return ""
	}
	var words []string
	var script, title, main bool
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "style", "noscript", "template":
				return
			case "script":
				script = true
				return
			case "title":
				title = true
			case "main":
				main = true
			}
		}
		if n.Type == html.TextNode {
			words = append(words, strings.Fields(n.Data)...)
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	if !title || !main || !script || len(words) == 0 {
		return ""
	}
	return strings.Join(words, " ")
}
func pageResult(want string, body []byte, err error) pageReport {
	switch {
	case errors.Is(err, flowconfig.ErrCDNCNAME):
		return pageReport{"pending", "Ожидаем CNAME ресурса Yandex Cloud."}
	case err != nil:
		return pageReport{"failed", err.Error()}
	case want == "":
		return pageReport{"unknown", "Нет подтверждённой версии шаблона для сравнения."}
	case siteIdentity(body) != want:
		return pageReport{"mismatch", "Страница отличается от установленного шаблона."}
	default:
		return pageReport{"ok", "Шаблон подтверждён"}
	}
}
func (a *APIPlane) expectedSite(ctx context.Context, project, node, domain string) string {
	var slug, digest string
	err := a.db.QueryRowContext(ctx, `SELECT t.slug,d.metadata_json->>'native_index_sha256'
    FROM decoy_site_deployments d JOIN decoy_site_templates t ON t.id=d.template_id JOIN nodes n ON d.node_id=n.id
    WHERE n.project_id=$1 AND n.id=$2 AND n.domain=$3 AND d.domain=$3 AND d.enabled AND d.deploy_status='deployed'
    AND d.metadata_json->>'cdn_site'='true' ORDER BY d.updated_at DESC LIMIT 1`, project, node, domain).Scan(&slug, &digest)
	if err != nil {
		return ""
	}
	page := []byte(selfsteal.Files(slug)["index.html"])
	if len(page) == 0 || fmt.Sprintf("%x", sha256.Sum256(page)) != digest {
		return ""
	}
	return siteIdentity(page)
}

type cdnReport struct {
	OriginPage  pageReport                   `json:"origin_page"`
	EdgePage    pageReport                   `json:"edge_page"`
	Pending     bool                         `json:"pending"`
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
	want := a.expectedSite(ctx, project, node, y.Origin)
	wg.Go(func() {
		page, err := y.HomePage(ctx, node, y.Origin, ip, false)
		out.OriginPage = pageResult(want, page, err)
	})
	wg.Go(func() {
		page, err := y.HomePage(ctx, node, y.Origin, ip, true)
		out.EdgePage = pageResult(want, page, err)
	})
	wg.Go(func() {
		if err := y.CheckOrigin(ctx, node, y.Origin, ip); err != nil {
			out.OriginError = err.Error()
		}
	})
	wg.Go(func() {
		if err := y.CheckEdge(ctx, node, y.Origin); err != nil {
			out.Pending = errors.Is(err, flowconfig.ErrCDNCNAME)
			out.EdgeError = err.Error()
		}
	})
	exits, err := availabilitystore.AppliedTransit(ctx, a.db, project, node)
	switch {
	case err != nil:
		out.ExitError = "Не удалось загрузить выходы применённых Flow."
	case len(exits) == 0:
		out.ExitError = "Нет опубликованных выходов с явным IPv4 или IPv6 на TCP/2053."
	default:
		worker := availabilitystore.Worker{DB: a.db}
		if a.agents != nil {
			worker.Wake = a.agents.NotifyTarget
		}
		out.Exits, err = worker.CheckTransit(ctx, project, node, exits)
		if err != nil {
			out.ExitError = err.Error()
		}
	}
	wg.Wait()
	passed := out.OriginPage.Status == "ok" && out.EdgePage.Status == "ok" && out.OriginError == "" && out.EdgeError == "" && out.ExitError == ""
	for _, exit := range out.Exits {
		passed = passed && exit.Code == "ok"
	}
	a.recordAudit(ctx, op, "node.cdn_check", "node", node, y.Origin, "Диагностика Yandex Cloud CDN", passed)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, 200, out)
}
