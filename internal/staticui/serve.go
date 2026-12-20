// Package staticui serves the shared static Next.js UI contract.
package staticui

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2/internal/httpencoding"
)

type cachedAsset struct {
	scriptPolicy string
	contentType  string
	cacheControl string
	body         []byte
	etag         string
	compressible bool
	gzipOnce     sync.Once
	gzipBody     []byte
	gzipETag     string
}

var gzipPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

// NewHandler serves an immutable static export (such as embed.FS) with cached
// ETags. Each asset is compressed once, only when a client requests gzip.
func NewHandler(static fs.FS) http.Handler {
	var cache sync.Map
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, static, &cache)
	})
}

// Serve serves the files produced by Next.js' static export.
//
// App Router emits a text RSC payload next to every HTML page and fetches it
// with the RSC request header during client-side navigation. Those files are
// an implementation detail, but a plain browser request to <route>.txt used to
// expose the payload as a public text page. Keep the files available to the
// Next.js runtime while making every ordinary .txt navigation fail closed.
func Serve(w http.ResponseWriter, r *http.Request, static fs.FS) {
	serve(w, r, static, nil)
}

func serve(w http.ResponseWriter, r *http.Request, static fs.FS, cache *sync.Map) {
	if ServeFlag(w, r) {
		return
	}
	if RetiredRoute(path.Clean("/" + r.URL.Path)) {
		http.NotFound(w, r)
		return
	}
	if dest := editorAliases[strings.TrimSuffix(strings.TrimSuffix(r.URL.Path, "/"), ".html")]; dest != "" {
		if _, err := fs.Stat(static, "new/connection-units/editor.html"); err == nil {
			http.Redirect(w, r, dest, http.StatusTemporaryRedirect)
			return
		}
	}
	// One exported React entry per editor. The project-scoped API resolves
	// the id. Never serve a cached HTML document for a missing asset.
	if name := editorPage(r.URL.Path); name != "" {
		if _, err := fs.Stat(static, name+".html"); err == nil {
			r = r.Clone(r.Context())
			r.URL.Path = "/" + name
		}
	}
	if strings.EqualFold(path.Ext(r.URL.Path), ".txt") {
		w.Header().Add("Vary", "RSC")
		if r.Header.Get("RSC") != "1" {
			// Do not let a shared cache reuse this 404 for a later RSC fetch even
			// if it does not implement Vary correctly.
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		serveFlight(w, r, static, cache)
		return
	}

	rawPath := strings.TrimPrefix(r.URL.Path, "/")

	// Candidate files to try in order. Next.js static export emits flat
	// "<route>.html" files (e.g. new.html, setup.html) alongside nested
	// "<route>/<sub>.html" directories — NOT "<route>/index.html". Without
	// the ".html" candidate below, a path like /new resolves the "new"
	// directory (skipped as IsDir), then "new/index.html" (missing), and
	// finally falls through to the root index.html — which redirects back
	// to /new, causing an infinite reload loop.
	candidates := []string{rawPath}
	if trimmed := strings.TrimSuffix(rawPath, "/"); trimmed != "" && !strings.HasSuffix(trimmed, ".html") {
		candidates = append(candidates, trimmed+".html")
	}
	if rawPath == "" || strings.HasSuffix(rawPath, "/") {
		candidates = append(candidates, rawPath+"index.html")
	} else {
		// Also try with /index.html (e.g. "setup" → "setup/index.html")
		candidates = append(candidates, rawPath+"/index.html")
	}
	// Dynamic routes in the static-exported admin UI are emitted once as a
	// placeholder shell, e.g. new/nodes/placeholder.html for /new/nodes/[id].
	// When the browser requests /new/nodes/<real-id> directly, serve the
	// parent placeholder shell and let the client router read the real URL.
	if parent := path.Dir(rawPath); parent != "." && parent != "/" {
		candidates = append(candidates, parent+"/placeholder.html")
	}
	// Always fall back to root index.html (SPA)
	candidates = append(candidates, "index.html")
	// Missing assets must be 404s, never a cacheable HTML redirect.
	if isAssetPath(rawPath) {
		candidates = []string{rawPath}
	}

	for _, p := range candidates {
		if cache != nil {
			if cached, ok := cache.Load(p); ok {
				if asset, ok := cached.(*cachedAsset); ok && asset != nil {
					writeAsset(w, r, p, asset)
					return
				}
				continue
			}
		}
		f, err := static.Open(p)
		if err != nil {
			continue
		}
		stat, err := f.Stat()
		if err != nil || stat.IsDir() {
			f.Close()
			continue
		}
		body, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		asset := buildCachedAsset(p, body)
		if cache != nil {
			actual, _ := cache.LoadOrStore(p, asset)
			asset = actual.(*cachedAsset)
		}
		writeAsset(w, r, p, asset)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "not found", http.StatusNotFound)
}

func buildCachedAsset(p string, body []byte) *cachedAsset {
	ct := mime.TypeByExtension(path.Ext(p))
	if ct == "" {
		ct = "application/octet-stream"
	}
	cacheControl := "no-cache"
	if strings.HasPrefix(p, "_assets/") || strings.HasPrefix(p, "_next/static/") {
		cacheControl = "public, max-age=31536000, immutable"
	}
	asset := newAsset(body, ct, cacheControl, isCompressible(p))
	if strings.HasPrefix(ct, "text/html") {
		asset.scriptPolicy = scriptPolicy(body)
	}
	return asset
}

func newAsset(body []byte, contentType, cacheControl string, compressible bool) *cachedAsset {
	sum := sha256.Sum256(body)
	return &cachedAsset{
		contentType:  contentType,
		cacheControl: cacheControl,
		body:         body,
		etag:         `"` + hex.EncodeToString(sum[:]) + `"`,
		compressible: compressible && len(body) >= 512,
	}
}

func (a *cachedAsset) compress() {
	if gz := compressBytes(a.body); len(gz) > 0 && len(gz) < len(a.body) {
		a.gzipBody = gz
		a.gzipETag = strings.TrimSuffix(a.etag, `"`) + `-gzip"`
	}
}

func writeAsset(w http.ResponseWriter, r *http.Request, name string, asset *cachedAsset) {
	if asset.scriptPolicy != "" {
		// Additional CSP headers are enforced alongside the outer server's
		// policy, preserving its framing, form and connection restrictions.
		w.Header().Add("Content-Security-Policy", asset.scriptPolicy)
	}
	w.Header().Set("Content-Type", asset.contentType)
	w.Header().Set("Cache-Control", asset.cacheControl)
	body, etag := asset.body, asset.etag
	if asset.compressible {
		w.Header().Add("Vary", "Accept-Encoding")
		if httpencoding.AcceptsGzip(r) {
			asset.gzipOnce.Do(asset.compress)
			if asset.gzipBody != nil {
				w.Header().Set("Content-Encoding", "gzip")
				body, etag = asset.gzipBody, asset.gzipETag
			}
		}
	}
	w.Header().Set("ETag", etag)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
}

func isCompressible(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".html", ".js", ".mjs", ".css", ".svg", ".json", ".txt", ".xml":
		return true
	}
	return false
}

func compressBytes(data []byte) []byte {
	var buf bytes.Buffer
	gz := gzipPool.Get().(*gzip.Writer)
	gz.Reset(&buf)
	_, err := gz.Write(data)
	closeErr := gz.Close()
	gzipPool.Put(gz)
	if err != nil || closeErr != nil {
		return nil
	}
	return buf.Bytes()
}

func isAssetPath(name string) bool {
	for _, prefix := range []string{"_assets/", "_next/", "assets/", "mascots/"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".avif", ".gif", ".svg", ".ico", ".js", ".css", ".woff", ".woff2", ".map":
		return true
	}
	return false
}

// Flight requests must never use the HTML/SPA fallback: Next treats an HTML
// response as a full-document navigation, remounting auth and workspaces.
// Dynamic routes have the same placeholder export for both HTML and Flight.
func serveFlight(w http.ResponseWriter, r *http.Request, static fs.FS, cache *sync.Map) {
	rawPath := strings.TrimPrefix(r.URL.Path, "/")
	if !fs.ValidPath(rawPath) {
		w.Header().Set("Cache-Control", "no-store")
		http.NotFound(w, r)
		return
	}
	route := strings.TrimSuffix(rawPath, path.Ext(rawPath))
	if strings.HasSuffix(rawPath, "/index.txt") {
		route = strings.TrimSuffix(rawPath, "/index.txt")
	}
	type candidate struct{ file, routeID string }
	candidates := []candidate{{file: rawPath}}
	if alternate := route + ".txt"; alternate != rawPath {
		candidates = append(candidates, candidate{file: alternate})
	}
	if parent := path.Dir(route); parent != "." && parent != "/" {
		candidates = append(candidates, candidate{parent + "/placeholder.txt", path.Base(route)})
	}
	for _, candidate := range candidates {
		asset := flightFile(static, cache, candidate.file)
		if asset == nil {
			continue
		}
		if candidate.routeID != "" {
			// The export's canonical path, dynamic segment and params contain
			// this JSON string. Keep their identity consistent with the URL so
			// navigating between two resources does not reuse placeholder state.
			routeID := candidate.routeID
			// Flight reserves a leading '$' for references; '$$' is a literal.
			if strings.HasPrefix(routeID, "$") {
				routeID = "$" + routeID
			}
			id, _ := json.Marshal(routeID)
			body := bytes.ReplaceAll(asset.body, []byte(`"placeholder"`), id)
			asset = newAsset(body, asset.contentType, asset.cacheControl, true)
		}
		writeAsset(w, r, candidate.file, asset)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.NotFound(w, r)
}

// Cache only files present in the immutable export. A route ID belongs to one
// request and must never become a cache key or modify a shared template.
func flightFile(static fs.FS, cache *sync.Map, name string) *cachedAsset {
	key := "flight:" + name
	if cache != nil {
		if cached, ok := cache.Load(key); ok {
			return cached.(*cachedAsset)
		}
	}
	body, err := fs.ReadFile(static, name)
	if err != nil {
		return nil
	}
	asset := newAsset(body, "text/plain; charset=utf-8", "private, no-cache", true)
	if cache != nil {
		actual, _ := cache.LoadOrStore(key, asset)
		return actual.(*cachedAsset)
	}
	return asset
}
