package subpage

import (
	"bytes"
	_ "embed"
	"net/http"
	"sync"

	"github.com/looksmm/AxottleV2/internal/adminui"
	"github.com/looksmm/AxottleV2/internal/subpage/horizon"
)

//go:embed admin.js
var source []byte

//go:embed admin.css
var editorStyle []byte

//go:embed primary.css
var primaryStyle []byte

//go:embed legacy.js
var adapter []byte

var preview = sync.OnceValue(func() adminui.Asset { return adminui.Encode(horizon.Preview()) })
var previewDocument = sync.OnceValues(func() (adminui.Asset, string) {
	content, policy := horizon.PreviewDocument()
	return adminui.Encode(content), policy
})
var editor = adminui.Editor(source, bytes.Join([][]byte{editorStyle, primaryStyle}, []byte("\n")))
var legacy = adminui.Route(editor, adapter)

const path = "/_next/static/chunks/app/new/subscription-page/"
const oldChunk = path + "page-9fe0fe557a4dae3c.js"
const previousChunk = path + "page-axottle-remnawave.js"
const newChunk = path + "page-axottle-subscription-130.js"

func AdjustLegacy(raw []byte) []byte {
	return bytes.ReplaceAll(raw, []byte(oldChunk[len("/_next/"):]), []byte(newChunk[len("/_next/"):]))
}

var serveEditor = adminui.Script(editor)
var serveRoute = adminui.Script(legacy)

func Asset(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Path {
	case "/axottle-assets/subscription-preview.html":
		asset, policy := previewDocument()
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Content-Security-Policy", policy)
		w.Header().Set("Referrer-Policy", "no-referrer")
		asset.Serve(w, r, "text/html; charset=utf-8", "")
	case "/axottle-assets/subscription-preview.txt":
		preview().Serve(w, r, "text/plain; charset=utf-8", "")
	case "/axottle-assets/subscription-page.js":
		serveEditor(w, r)
	case oldChunk, previousChunk, newChunk, path + "page-axottle-horizon.js":
		serveRoute(w, r)
	default:
		return false
	}
	return true
}
