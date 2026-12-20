package flowtools

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/looksmm/AxottleV2/internal/adminui"
	"github.com/looksmm/AxottleV2/internal/httpencoding"
	buttontheme "github.com/looksmm/AxottleV2/web/admin/components/new/button-theme"
	"github.com/looksmm/AxottleV2/web/admin/components/new/operations"
)

//go:embed canvas.js
var script []byte

//go:embed selfsteal.js
var diagnosticsScript []byte

//go:embed ipv6.js
var ipv6Script []byte

//go:embed studio.js
var studioScript []byte

//go:embed operations.js
var operationsScript []byte

//go:embed region.js
var regionScript []byte

//go:embed pool_geo.js
var poolGeoScript []byte

//go:embed pool_rollout.js
var poolRolloutScript []byte

//go:embed warp.js
var warpScript []byte

//go:embed pointjson.js
var pointJSONScript []byte

//go:embed configurator.js
var configuratorScript []byte

//go:embed reality_defaults.js
var realityDefaultsScript []byte

//go:embed node_directory.js
var directoryScript []byte

//go:embed node_polling.js
var pollingScript []byte

//go:embed operations.css
var stylesheet []byte

var Build = "dev"
var ChannelOnly string

func buildClient(footer string) adminui.Asset {
	body := bytes.Join([][]byte{
		[]byte("const flowLinksEnabled = " + strconv.FormatBool(ChannelOnly != "true") + ";\n"),
		[]byte("const nativeButtonTheme = "), buttontheme.JSON, []byte(";\n"), script, diagnosticsScript, ipv6Script, warpScript, regionScript, poolGeoScript, poolRolloutScript, directoryScript, pollingScript, realityDefaultsScript, configuratorScript, pointJSONScript, operationsScript, studioScript, []byte(footer),
	}, nil)
	return adminui.Encode(body)
}

var moduleAsset = sync.OnceValue(func() adminui.Asset { return buildClient("\nexport { panelFetch };\nexport { studioPanels };\n") })

// Pre-192 static exports have no adapter in the panel API module.
var scriptAsset = sync.OnceValue(func() adminui.Asset { return buildClient("\nwindow.fetch=panelFetch;\n") })

var styleAsset = sync.OnceValue(func() adminui.Asset {
	return adminui.Encode(bytes.Join([][]byte{adminui.Fields, stylesheet, operations.Forms}, nil))
})

var injectGzipPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

// AcceptsGzip reports whether the client accepts gzip encoding and has not requested a byte range.
func AcceptsGzip(r *http.Request) bool {
	return httpencoding.AcceptsGzip(r)
}

func Styles(w http.ResponseWriter, r *http.Request) {
	styleAsset().Serve(w, r, "text/css; charset=utf-8", Build)
}
func Script(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Axottle-Flow-Build", Build)
	if !r.URL.Query().Has("v") && !r.URL.Query().Has("legacy") {
		moduleAsset().Serve(w, r, "text/javascript; charset=utf-8", "")
		return
	}
	scriptAsset().Serve(w, r, "text/javascript; charset=utf-8", Build)
}

// PageAssets is shared by the standalone UI and the paired Engine proxy.
// A module-aware UI imports its own API adapter. Loading it twice would
// duplicate observers and override the application's session handler.
func PageAssets(page []byte) []byte {
	version := ""
	if Build != "" {
		version = "?v=" + url.QueryEscape(Build)
	}
	css, js := "", ""
	if !bytes.Contains(page, []byte("/axottle-assets/operations.css")) {
		css = `<link rel="stylesheet" href="/axottle-assets/operations.css` + version + `">`
	}
	if !bytes.Contains(page, []byte(`<meta name="axottle-client" content="module">`)) && !bytes.Contains(page, []byte("/axottle-assets/flow-tools.js")) {
		if version == "" {
			version = "?legacy"
		}
		js = `<script type="module" src="/axottle-assets/flow-tools.js` + version + `"></script>`
	}
	return []byte(css + js)
}
func Document(r *http.Request) bool {
	return r.Method == "GET" && strings.Contains(r.Header.Get("Accept"), "text/html") && r.Header.Get("RSC") == "" && r.Header.Get("Range") == "" && (r.URL.Path == "/" || r.URL.Path == "/login" || r.URL.Path == "/setup" || strings.HasPrefix(r.URL.Path, "/new/") || r.URL.Path == "/new")
}
func Inject(resp *http.Response) error {
	return injectResponse(resp, false)
}
func InjectEncoded(wantGzip bool) func(*http.Response) error {
	return func(resp *http.Response) error {
		return injectResponse(resp, wantGzip)
	}
}
func injectResponse(resp *http.Response, wantGzip bool) error {
	typ, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != 200 || typ != "text/html" || (resp.Header.Get("Content-Encoding") != "" && resp.Header.Get("Content-Encoding") != "identity") {
		return nil
	}
	const max = 4 << 20
	if resp.ContentLength > max {
		return nil
	}
	body := resp.Body
	var buf bytes.Buffer
	if resp.ContentLength > 0 {
		buf.Grow(int(resp.ContentLength) + bytes.MinRead)
	}
	_, err := buf.ReadFrom(io.LimitReader(body, max+1))
	prefix := buf.Bytes()
	if err != nil {
		_ = body.Close()
		return err
	}
	if len(prefix) > max {
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(prefix), body), body}
		return nil
	}
	_ = body.Close()
	var content io.Reader = bytes.NewReader(prefix)
	length := len(prefix)
	i := bytes.LastIndex(prefix, []byte("</body>"))
	marker := PageAssets(prefix)
	if i >= 0 {
		content = io.MultiReader(bytes.NewReader(prefix[:i]), bytes.NewReader(marker), bytes.NewReader(prefix[i:]))
		length += len(marker)
		for _, key := range []string{"ETag", "Last-Modified", "Content-MD5", "Accept-Ranges", "Digest"} {
			resp.Header.Del(key)
		}
		resp.Header.Set("Cache-Control", "private, no-store")
	}
	if wantGzip && length >= 512 {
		var compressed bytes.Buffer
		gz := injectGzipPool.Get().(*gzip.Writer)
		gz.Reset(&compressed)
		_, copyErr := io.Copy(gz, content)
		closeErr := gz.Close()
		injectGzipPool.Put(gz)
		if copyErr == nil && closeErr == nil && compressed.Len() < length {
			out := compressed.Bytes()
			resp.Header.Set("Content-Encoding", "gzip")
			resp.Header.Add("Vary", "Accept-Encoding")
			resp.Body = io.NopCloser(bytes.NewReader(out))
			resp.ContentLength = int64(len(out))
			resp.Header.Set("Content-Length", strconv.Itoa(len(out)))
			return nil
		}
		// Fallback to uncompressed if compression did not shrink the body.
		if i >= 0 {
			content = io.MultiReader(bytes.NewReader(prefix[:i]), bytes.NewReader(marker), bytes.NewReader(prefix[i:]))
		} else {
			content = bytes.NewReader(prefix)
		}
	}
	resp.Body = io.NopCloser(content)
	resp.ContentLength = int64(length)
	resp.Header.Set("Content-Length", strconv.Itoa(length))
	return nil
}
