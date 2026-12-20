// Package cdnsite is shared by the SSH installer and the site publisher.
// Both must agree on the exact configuration that the installer owns.
package cdnsite

import (
	_ "embed"
	"github.com/looksmm/AxottleV2/internal/flowconfig"
	"strings"
)

//go:embed nginx.conf
var template string

// ShellTemplate quotes Nginx variables in the installer's unquoted heredoc.
// Only these five variables are expanded by the installer.
func ShellTemplate() string {
	return strings.NewReplacer("$origin", "$origin", "$edge", "$edge", "$listen", "$listen", "$endpoint", "$endpoint", "$cert", "$cert", "$", `\$`).Replace(template)
}

const emptyRoot = "    location / { return 404; }\n"

// ReadyPage is the exact root served by pre-1.6.4 origins.
const readyPage = `    location = / {
        default_type text/html;
        return 200 '<!doctype html><meta charset="utf-8"><title>CDN</title><p>CDN origin is ready.</p>';
    }
`

// Rewrite accepts only installer output or a previously bound static root.
// A custom virtual host must never be replaced, even if its name matches.
func Rewrite(current string, y flowconfig.YandexOrigin, previousRoot, nextRoot string) (string, bool) {
	for _, listen := range []string{"listen 443 ssl; http2 on;", "listen 443 ssl http2;"} {
		base := strings.NewReplacer("$origin", y.Origin, "$edge", y.Address, "$endpoint", y.Path, "$cert", "/etc/letsencrypt/live/"+y.Origin, "$listen", listen).Replace(template)
		withRoot := func(root string) string {
			return strings.Replace(base, emptyRoot, "    location / {\n        root "+root+";\n        index index.html;\n        try_files $uri $uri/ =404;\n    }\n", 1)
		}
		next := withRoot(nextRoot)
		if current == next || previousRoot != "" && current == withRoot(previousRoot) {
			return next, true
		}
		const health = "    location = "
		if previousRoot == "" && (current == base || current == strings.Replace(base, health, readyPage+health, 1)) {
			return next, true
		}
	}
	return "", false
}
