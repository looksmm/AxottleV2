package franchise

import (
	"bytes"
	_ "embed"
	"net/http"
	"strings"
	"time"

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
var legacy = bytes.Join([][]byte{editor, []byte(`
(self.webpackChunk_N_E=self.webpackChunk_N_E||[]).push([[1141995],{
114183190(module,exports,require){require.r(exports);require.d(exports,{default:()=>Page});function Page(){return require(95155).jsx('axottle-franchises',{})}},
114108724(module,exports,require){Promise.resolve().then(require.bind(require,114183190))}
},require=>require(114108724)]);`)}, []byte("\n"))

func Asset(w http.ResponseWriter, r *http.Request) bool {
	var data []byte
	switch r.URL.Path {
	case "/axottle-assets/franchises.js":
		data = editor
	case "/_next/static/chunks/app/new/franchises/page-axottle-franchises-141.js":
		data = legacy
	default:
		return false
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "franchises.js", time.Time{}, bytes.NewReader(data))
	return true
}
