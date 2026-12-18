package staticui

import "strings"

func editorPage(url string) string {
	p := strings.Split(strings.Trim(url, "/"), "/")
	if len(p) != 3 || p[0] != "new" || p[2] == "" || p[2] == "verification" || p[2] == "editor" {
		return ""
	}
	for _, r := range p[2] {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return ""
		}
	}
	switch p[1] {
	case "connection-units", "node-groups", "nodes":
		return "new/" + p[1] + "/editor"
	}
	return ""
}

// Old bookmarks resolve to the same project-scoped React screens.
var editorAliases = map[string]string{
	"/new/abuse":                 "/new/settings?tab=abuse",
	"/new/telegram":              "/new/settings?tab=telegram",
	"/new/monitoring":            "/new/health",
	"/new/journal":               "/new/audit-log",
	"/new/logs":                  "/new/audit-log",
	"/new/fleet":                 "/new/nodes",
	"/new/geo":                   "/new/geo-assets",
	"/new/integrations":          "/new/settings",
	"/new/pools":                 "/new/node-groups",
	"/new/remnawave":             "/new/connections",
	"/new/remnawave-connections": "/new/connections",
	"/new/onboarding":            "/new",
	"/new/subscriptions":         "/new/subscription-page",
	"/new/sites":                 "/new/nodes?tab=site",
	"/new/selfsteal":             "/new/nodes?tab=site",
	"/new/decoy":                 "/new/nodes?tab=site",
	"/new/tasks":                 "/new/nodes?tab=tasks",
}
