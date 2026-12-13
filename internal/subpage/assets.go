package subpage

import (
	"bytes"
	_ "embed"
	"net/http"
	"time"

	"github.com/looksmm/axottle/internal/adminui"
	"github.com/looksmm/axottle/internal/subpage/horizon"
)

//go:embed admin.js
var source []byte

//go:embed legacy.js
var adapter []byte

var preview = horizon.Preview()
var editor = adminui.Editor(source)
var legacy = bytes.Join([][]byte{editor, adapter}, []byte("\n"))

const path = "/_next/static/chunks/app/new/subscription-page/"
const oldChunk = path + "page-9fe0fe557a4dae3c.js"
const previousChunk = path + "page-axottle-remnawave.js"
const newChunk = path + "page-axottle-subscription-130.js"

func AdjustLegacy(raw []byte) []byte {
	return bytes.ReplaceAll(raw, []byte(oldChunk[len("/_next/"):]), []byte(newChunk[len("/_next/"):]))
}

func Asset(w http.ResponseWriter, r *http.Request) bool {
	var data []byte
	mime := "text/javascript; charset=utf-8"
	switch r.URL.Path {
	case "/axottle-assets/subscription-preview.txt":
		data = preview
		mime = "text/plain; charset=utf-8"
	case "/axottle-assets/subscription-page.js":
		data = editor
	case oldChunk, previousChunk, newChunk, path + "page-axottle-horizon.js":
		data = legacy
	default:
		return false
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.WriteHeader(405)
		return true
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "subscription-page.js", time.Time{}, bytes.NewReader(data))
	return true
}
