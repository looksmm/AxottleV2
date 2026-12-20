// Package coreui embeds only the independently built public interface.
package coreui

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"strings"

	"github.com/looksmm/AxottleV2/internal/staticui"
)

//go:embed all:static
var files embed.FS

func Handler() http.Handler {
	sub, _ := fs.Sub(files, "static")
	return serveUI(sub)
}

func serveUI(static fs.FS) http.Handler {
	next := staticui.NewHandler(static)
	// Older exports and source-only test builds have no image manifest.
	raw, err := fs.ReadFile(static, "image-aliases.json")
	var aliases map[string]string
	if err != nil || json.Unmarshal(raw, &aliases) != nil || len(aliases) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Old bookmarks must pick up the new content hash after each release.
		if target := aliases[r.URL.Path]; strings.HasPrefix(target, "/_assets/") && fs.ValidPath(target[1:]) {
			w.Header().Set("Cache-Control", "no-cache")
			http.Redirect(w, r, target, http.StatusTemporaryRedirect)
			return
		}
		next.ServeHTTP(w, r)
	})
}
