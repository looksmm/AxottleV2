package adminui

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2/internal/httpencoding"
)

// Asset stores only static content. Never cache a project response here.
type Asset struct {
	raw      []byte
	etag     string
	gzipped  []byte
	gzipETag string
}

func Encode(raw []byte) Asset {
	tag := assetETag(raw)
	var gz bytes.Buffer
	w, err := gzip.NewWriterLevel(&gz, gzip.BestCompression)
	if err == nil {
		if _, werr := w.Write(raw); werr == nil && w.Close() == nil && gz.Len() < len(raw) {
			return Asset{
				raw:      raw,
				etag:     tag,
				gzipped:  gz.Bytes(),
				gzipETag: `"` + strings.Trim(tag, `"`) + `-gzip"`,
			}
		}
	}
	return Asset{raw: raw, etag: tag}
}

func assetETag(data []byte) string { return fmt.Sprintf(`"%x"`, sha256.Sum256(data)) }

func (asset Asset) Serve(w http.ResponseWriter, r *http.Request, kind, build string) {
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(405)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", kind)
	w.Header().Add("Vary", "Accept-Encoding")
	w.Header().Set("Cache-Control", "no-cache")
	if build != "" && build != "dev" && r.URL.Query().Get("v") == build {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	if len(asset.gzipped) > 0 && httpencoding.AcceptsGzip(r) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("ETag", asset.gzipETag)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(asset.gzipped))
		return
	}
	w.Header().Set("ETag", asset.etag)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(asset.raw))
}

// Script compresses a route once, on first use. Unversioned URLs revalidate.
func Script(raw []byte) http.HandlerFunc {
	asset := sync.OnceValue(func() Asset { return Encode(raw) })
	return func(w http.ResponseWriter, r *http.Request) {
		asset().Serve(w, r, "text/javascript; charset=utf-8", "")
	}
}
