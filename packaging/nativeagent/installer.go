// Package nativeagent serves the stable fork's node installer.
package nativeagent

import (
	_ "embed"
	"net/http"
	"regexp"
	"strings"

	"github.com/looksmm/AxottleV2/packaging/fork"
)

//go:embed install.sh
var template string
var sequence = regexp.MustCompile("^[1-9][0-9]{0,5}$")
var commit = regexp.MustCompile("^[0-9a-f]{40}$")

// Script returns the same pinned installer for HTTP enrollment and SSH setup.
func Script(build, revision string) string {
	if !sequence.MatchString(build) || !commit.MatchString(revision) {
		return ""
	}
	return strings.NewReplacer("@SEQUENCE@", build, "@REVISION@", revision, "@PUBLIC_KEY@", strings.TrimSpace(fork.PublicKey)).Replace(template)
}

// UpdateDriver is shipped inside signed node tools. It has no enrollment
// target and cannot be used to replace the registration on an existing node.
func UpdateDriver() string {
	return strings.NewReplacer("@SEQUENCE@", "0", "@REVISION@", "", "@PUBLIC_KEY@", strings.TrimSpace(fork.PublicKey)).Replace(template)
}

func Serve(w http.ResponseWriter, r *http.Request, build, revision string) {
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(405)
		return
	}
	script := Script(build, revision)
	if script == "" {
		http.Error(w, "A signed panel release is required", 503)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == "GET" {
		_, _ = w.Write([]byte(script))
	}
}
