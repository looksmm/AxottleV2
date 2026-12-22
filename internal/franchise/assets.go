package franchise

import (
	"bytes"
	_ "embed"
	"net/http"
	"strings"

	"github.com/looksmm/AxottleV2-web/components/new/franchise-art"
	"github.com/looksmm/AxottleV2/internal/adminui"
	"github.com/looksmm/AxottleV2/internal/statuspage"
	"github.com/looksmm/AxottleV2/internal/subpage/horizon"
)

//go:embed admin.js
var source []byte
var editor = func() []byte {
	script, _ := statuspage.HorizonArtwork()
	script = strings.Replace(script, "document.querySelector('#' + id)", "document.createElement('canvas')", 1)
	script = strings.Replace(script, "return c;", "artCanvas = el; return c;", 1)
	return adminui.Editor(bytes.Join([][]byte{[]byte("let artCanvas;const iconDefaults="), Encode(icons), []byte(";"), []byte(script), source}, []byte("\n")))
}()
var legacy = adminui.Route(editor, []byte(`
(self.webpackChunk_N_E=self.webpackChunk_N_E||[]).push([[1141995],{
114183190(module,exports,require){require.r(exports);require.d(exports,{default:()=>Page});const Page=exportedPage('axottle-franchises',require)},
114108724(module,exports,require){Promise.resolve().then(require.bind(require,114183190))}
},require=>require(114108724)]);`))

var serveEditor = adminui.Script(editor)
var serveRoute = adminui.Script(legacy)

func franchiseAsset(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != "GET" && r.Method != "HEAD" {
		return false
	}
	var kind, body string
	switch r.URL.Path {
	case "/assets/franchise/cabinet.css":
		kind = "text/css"
		body = ownerStyles
	case "/assets/franchise/cabinet.js":
		kind = "text/javascript"
		body = ownerScript
	case "/assets/franchise/landscape.js":
		kind = "text/javascript"
		body = horizon.Landscape
	case "/assets/franchise/horizon.css":
		kind = "text/css"
		body = horizon.Styles
	case "/assets/franchise/horizon.js":
		kind = "text/javascript"
		body = horizon.Script
	case "/assets/franchise/fonts.txt":
		kind = "text/plain"
		body = horizon.FontLicenses() + brandLicenses
	default:
		return false
	}
	w.Header().Set("Content-Type", kind+"; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write([]byte(body))
	return true
}

func Asset(w http.ResponseWriter, r *http.Request) bool {
	if franchiseAsset(w, r) {
		return true
	}
	switch r.URL.Path {
	case "/axottle-assets/franchise-art.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src data:; img-src 'self' data: blob:; frame-ancestors 'none'; form-action 'none'; base-uri 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Write([]byte(artHTML))
	case "/assets/franchise/renderer.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(franchiseart.Renderer)
	case "/assets/franchise/art.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write([]byte(artJS))
	case "/assets/franchise/typography.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Write([]byte(generatorFonts))
	case "/assets/franchise/art.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Write([]byte(generatorStyles))
	case "/assets/franchise/brand.svg":
		_, art := statuspage.HorizonArtwork()
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Write(art["mark.svg"])
	case "/axottle-assets/franchise-preview.html":
		// Only this sample page can be framed by the same panel. It contains no account data.
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Referrer-Policy", "no-referrer")
		page, policy := horizon.FranchisePreview()
		w.Header().Set("Content-Security-Policy", policy)
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Write([]byte(page))
	case "/axottle-assets/franchises.js":
		serveEditor(w, r)
	case "/_next/static/chunks/app/new/franchises/page-axottle-franchises-141.js":
		serveRoute(w, r)
	default:
		return false
	}
	return true
}
