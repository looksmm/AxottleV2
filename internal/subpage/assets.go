package subpage

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2/internal/adminui"
	"github.com/looksmm/AxottleV2/internal/subpage/horizon"
)

//go:embed horizon/web/colors.js
var colors []byte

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

const editorPrefix = "/axottle-assets/subscription-page/"

// Include shared controls and all CSS in the version, even when only Web changed.
// The registration guard in admin.js leaves an older live element untouched.
func versionEditor(script, style []byte) ([]byte, string) {
	version := fmt.Sprintf("%x", sha256.Sum256(adminui.Editor(script, style)))
	tagged := bytes.Join([][]byte{script, []byte(fmt.Sprintf("Editor.assetVersion = %q;", version))}, []byte("\n"))
	return adminui.Editor(tagged, style), version
}

var editor, editorVersion = versionEditor(bytes.Join([][]byte{colors, source}, []byte("\n")), bytes.Join([][]byte{editorStyle, primaryStyle}, []byte("\n")))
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
	case editorPrefix + "revision":
		w.Header().Set("Cache-Control", "private, no-store")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(editorVersion))
	case "/axottle-assets/subscription-page.js", editorPrefix + editorVersion + ".js":
		serveEditor(w, r)
	case oldChunk, previousChunk, newChunk, path + "page-axottle-horizon.js":
		serveRoute(w, r)
	default:
		if strings.HasPrefix(r.URL.Path, editorPrefix) {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return true
		}
		return false
	}
	return true
}
