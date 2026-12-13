package subpage

import (
	"bytes"
	"embed"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/looksmm/axottle/internal/adminui"
	"github.com/looksmm/axottle/internal/statuspage"
)

//go:embed web/widgets.bundle.js web/account.js web/account.css web/start.js web/notices.txt admin.js legacy.js
var assets embed.FS

func read(name string) []byte {
	data, err := assets.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return data
}
func bundle() []byte {
	script, files := statuspage.HorizonArtwork()
	art := map[string]string{}
	for k, v := range files {
		mime := "font/woff2"
		if strings.HasSuffix(k, "svg") {
			mime = "image/svg+xml"
		}
		art[k] = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(v)
	}
	data, _ := json.Marshal(art)
	style, _ := json.Marshal(string(read("web/account.css")))
	return bytes.Join([][]byte{
		[]byte("(()=>{\n'use strict';\nconst artwork="), data, []byte(";\nconst style="), style, []byte(";\n"),
		[]byte("function drawSky(canvas){\n"), []byte(script), []byte("\nmountain(canvas);\n}\n"),
		read("web/widgets.bundle.js"), []byte("\n"), read("web/account.js"), []byte("\n"),
	}, nil)
}

var shared = bundle()
var client = bytes.Join([][]byte{shared, read("web/start.js"), []byte("\n})();\n"), read("web/notices.txt")}, nil)
var editor = adminui.Editor(bytes.Join([][]byte{shared, read("admin.js"), []byte("\n})();")}, nil))
var legacy = bytes.Join([][]byte{editor, read("legacy.js")}, []byte("\n"))

const path = "/_next/static/chunks/app/new/subscription-page/"
const oldChunk = path + "page-9fe0fe557a4dae3c.js"
const newChunk = path + "page-axottle-horizon.js"

func AdjustLegacy(raw []byte) []byte {
	return bytes.ReplaceAll(raw, []byte(oldChunk[len("/_next/"):]), []byte(newChunk[len("/_next/"):]))
}

func Asset(w http.ResponseWriter, r *http.Request) bool {
	var data []byte
	switch r.URL.Path {
	case "/axottle-assets/subscription-page.js":
		data = editor
	case oldChunk, newChunk:
		data = legacy
	case "/axottle-assets/subscription-horizon.js":
		data = client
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
	http.ServeContent(w, r, "subscription-horizon.js", time.Time{}, bytes.NewReader(data))
	return true
}
