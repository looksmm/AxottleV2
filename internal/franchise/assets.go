package franchise

import (
	"bytes"
	_ "embed"
	"net/http"
	"strings"

	"github.com/looksmm/axottle/internal/adminui"
	"github.com/looksmm/axottle/internal/statuspage"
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

func Asset(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Path {
	case "/axottle-assets/franchises.js":
		serveEditor(w, r)
	case "/_next/static/chunks/app/new/franchises/page-axottle-franchises-141.js":
		serveRoute(w, r)
	default:
		return false
	}
	return true
}
