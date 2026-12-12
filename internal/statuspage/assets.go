package statuspage

import (
	"bytes"
	_ "embed"
	"net/http"
	"time"

	"github.com/looksmm/axottle/internal/adminui"
)

//go:embed admin.js
var editorSource []byte

var editor = adminui.Editor(editorSource)

//go:embed legacy.js
var adapter []byte

// The previous Next.js export routes this module through both HTML and Flight.
// Match exactly the known entrypoint, leaving other UI builds untouched.
const oldChunk = "/_next/static/chunks/app/new/statuspage/page-36b1f8aba14e62aa.js"
const newChunk = "/_next/static/chunks/app/new/statuspage/page-axottle-horizon.js"

func AdjustLegacy(raw []byte) []byte {
	return bytes.ReplaceAll(raw, []byte(oldChunk[len("/_next/"):]), []byte(newChunk[len("/_next/"):]))
}
func AdminAsset(w http.ResponseWriter, r *http.Request) bool {
	var data []byte
	switch r.URL.Path {
	case "/axottle-assets/statuspage.js":
		data = editor
	case oldChunk, newChunk:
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
	http.ServeContent(w, r, "statuspage.js", time.Time{}, bytes.NewReader(data))
	return true
}
