// Package selfsteal owns the static files that can be sent to a node.
// Database descriptors alone are not executable release bundles.
package selfsteal

import _ "embed"

//go:embed inkdown.html
var inkdown string

func Files(slug string) map[string]string {
	switch slug {
	case "inkdown":
		return map[string]string{"index.html": inkdown, "robots.txt": "User-agent: *\nDisallow: /\n"}
	default:
		return utilitySite(slug)
	}
}
