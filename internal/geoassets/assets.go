package geoassets

import (
	"bytes"
	_ "embed"
	"net/http"
	"time"

	"github.com/looksmm/axottle/internal/adminui"
)

//go:embed admin.js
var editorSource []byte

//go:embed routing.js
var routingEditor []byte

//go:embed clients.js
var clientEditor []byte

var editor = adminui.Editor(bytes.Join([][]byte{routingEditor, clientEditor, editorSource}, []byte("\n")))

//go:embed legacy.js
var adapter []byte

// The previous Next.js export routes this module through both HTML and Flight.
// Match exactly the known entrypoint, leaving other UI builds untouched.
const oldChunk = "/_next/static/chunks/app/new/geo-assets/page-0eb74e285370a57a.js"
const newChunk = "/_next/static/chunks/app/new/geo-assets/page-axottle-direct.js"

func AdjustLegacy(raw []byte) []byte {
	return bytes.ReplaceAll(raw, []byte(oldChunk[len("/_next/"):]), []byte(newChunk[len("/_next/"):]))
}
func AdminAsset(w http.ResponseWriter, r *http.Request) bool {
	var data []byte
	switch r.URL.Path {
	case "/axottle-assets/geo-assets.js":
		data = editor
	case newChunk:
		data = bytes.Join([][]byte{editor, adapter}, []byte("\n"))
	default:
		return false
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.WriteHeader(405)
		return true
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "geo-assets.js", time.Time{}, bytes.NewReader(data))
	return true
}
