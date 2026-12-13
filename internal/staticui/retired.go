package staticui

import "strings"

// RetiredRoute prevents old exports, SPA fallbacks and paired Engines from
// serving removed modules. Match route boundaries, not project names.
func RetiredRoute(p string) bool {
	for _, root := range []string{
		"/api/v1/support", "/new/support", "/support", "/support-panel", "/_next/static/chunks/app/new/support",
		"/new/cdn", "/_next/static/chunks/app/new/cdn", "/api/v1/cdn", "/api/v1/cdn-provider", "/api/v1/cdn-providers",
		"/api/v1/cdn-provider-accounts", "/api/v1/telegram-proxies",
		"/new/providers", "/api/v1/providers", "/_next/static/chunks/app/new/providers",
		"/new/telepurte", "/telepurte", "/api/v1/telepurte", "/_next/static/chunks/app/new/telepurte",
	} {
		if p == root || strings.HasPrefix(p, root+"/") || p == root+".html" || p == root+".txt" || strings.HasPrefix(p, root+".segments/") {
			return true
		}
	}
	return false
}
