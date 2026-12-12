package staticui

import "strings"

// RetiredRoute prevents old exports, SPA fallbacks and paired Engines from
// serving the removed help desk. Match route boundaries, not project names.
func RetiredRoute(p string) bool {
	for _, root := range []string{"/api/v1/support", "/new/support", "/support", "/support-panel", "/_next/static/chunks/app/new/support"} {
		if p == root || strings.HasPrefix(p, root+"/") || p == root+".html" || p == root+".txt" || strings.HasPrefix(p, root+".segments/") {
			return true
		}
	}
	return false
}
