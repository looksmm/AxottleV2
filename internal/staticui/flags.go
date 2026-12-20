package staticui

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/looksmm/AxottleV2/internal/countryflags"
)

// Both the embedded panel and the optional external static export use the
// country catalog shipped with Core, without any third-party image requests.
func ServeFlag(w http.ResponseWriter, r *http.Request) bool {
	name, ok := strings.CutPrefix(r.URL.Path, "/assets/flags/")
	if !ok || strings.Contains(name, "/") || !strings.HasSuffix(name, ".svg") || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return false
	}
	svg, ok := renderFlagSVG(name)
	if !ok {
		return false
	}
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(svg)
	}
	return true
}

func renderFlagSVG(filename string) ([]byte, bool) {
	base := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(filename), ".svg"))
	if base == "" {
		return nil, false
	}
	if svg, ok := countryflags.Lookup(base); ok {
		return []byte(svg), true
	}
	if len(base) == 2 && base[0] >= 'a' && base[0] <= 'z' && base[1] >= 'a' && base[1] <= 'z' {
		code := strings.ToUpper(base)
		svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 48"><rect width="64" height="48" rx="6" fill="#1f2937"/><text x="32" y="30" text-anchor="middle" font-family="system-ui,sans-serif" font-size="20" font-weight="700" fill="#e5e7eb">%s</text></svg>`, code)
		return []byte(svg), true
	}
	svg, _ := countryflags.Lookup("unknown")
	return []byte(svg), true
}
