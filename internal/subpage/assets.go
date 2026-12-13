package subpage

import (
	"bytes"
	_ "embed"
	"net/http"
	"time"

	"github.com/looksmm/axottle/internal/adminui"
)

//go:embed admin.js
var source []byte

//go:embed legacy.js
var adapter []byte

var editor = adminui.Editor(source)
var legacy = bytes.Join([][]byte{editor, adapter}, []byte("\n"))

const path = "/_next/static/chunks/app/new/subscription-page/"
const oldChunk = path + "page-9fe0fe557a4dae3c.js"
const newChunk = path + "page-axottle-remnawave.js"

func AdjustLegacy(raw []byte) []byte {
	return bytes.ReplaceAll(raw, []byte(oldChunk[len("/_next/"):]), []byte(newChunk[len("/_next/"):]))
}

func Asset(w http.ResponseWriter, r *http.Request) bool {
	var data []byte
	switch r.URL.Path {
	case "/axottle-assets/subscription-page.js":
		data = editor
	case oldChunk, newChunk, path + "page-axottle-horizon.js":
		data = legacy
	default:
		return false
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.WriteHeader(405)
		return true
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "subscription-page.js", time.Time{}, bytes.NewReader(data))
	return true
}
