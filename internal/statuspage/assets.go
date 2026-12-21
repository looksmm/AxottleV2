package statuspage

import (
	"bytes"
	_ "embed"
	"net/http"

	"github.com/looksmm/AxottleV2/internal/adminui"
	"github.com/looksmm/AxottleV2/internal/countryflags"
)

//go:embed admin.js
var editorSource []byte

//go:embed admin.css
var editorStyle []byte

//go:embed flags.js
var flagsSource []byte

// Keep the same two public URLs even on installations with strict proxy
// allowlists. Both scripts use the same local artwork and country names.
func withFlags(source []byte) []byte {
	return bytes.Join([][]byte{
		[]byte("'use strict';\nconst flagCatalog = "), []byte(countryflags.Catalog),
		[]byte(";\n"), flagsSource, []byte("\n"), source,
	}, nil)
}

var editor = adminui.Editor(withFlags(editorSource), editorStyle)
var statusScript = withFlags(horizonFile("site.js"))

//go:embed legacy.js
var adapter []byte

// The previous Next.js export routes this module through both HTML and Flight.
// Match exactly the known entrypoint, leaving other UI builds untouched.
const oldChunk = "/_next/static/chunks/app/new/statuspage/page-36b1f8aba14e62aa.js"
const newChunk = "/_next/static/chunks/app/new/statuspage/page-axottle-horizon.js"

func AdjustLegacy(raw []byte) []byte {
	return bytes.ReplaceAll(raw, []byte(oldChunk[len("/_next/"):]), []byte(newChunk[len("/_next/"):]))
}

var serveEditor = adminui.Script(editor)
var serveRoute = adminui.Script(adminui.Route(editor, adapter))

func AdminAsset(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Path {
	case "/axottle-assets/statuspage.js":
		serveEditor(w, r)
	case oldChunk, newChunk:
		serveRoute(w, r)
	default:
		return false
	}
	return true
}
