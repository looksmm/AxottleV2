package core

import (
	"io"
	"net/http"
	"strings"

	"github.com/looksmm/AxottleV2-sdk/selfsteal"
	"github.com/looksmm/AxottleV2/internal/flowtools"
	"github.com/looksmm/AxottleV2/packaging/agentupdates"
	"github.com/looksmm/AxottleV2/packaging/nativeagent"
)

func (s *Server) serveInstallAndAssets(w http.ResponseWriter, r *http.Request) bool {
	if strings.HasPrefix(r.URL.Path, nativeagent.ReleasePath) && s.agentReleases != nil {
		s.agentReleases.ServeHTTP(w, r)
		return true
	}
	if r.URL.Path == "/install/looksmm-agent.sh" || r.URL.Path == "/install/axottle-agent.sh" {
		build, commit := flowtools.AgentBuild()
		nativeagent.Serve(w, r, build, commit)
		return true
	}
	switch r.URL.Path {
	case "/install/axottle-agent-linux-amd64", "/install/axottle-agent-linux-arm64", "/install/axottle-agent-schedule.sh":
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		build, revision := flowtools.AgentBuild()
		if !nativeagent.Pinned(build, revision) || s.agentReleases == nil {
			http.Error(w, "A paired AxottleV2 agent release is required", http.StatusServiceUnavailable)
			return true
		}
		if r.URL.Path == "/install/axottle-agent-schedule.sh" {
			agentupdates.Serve(w, r)
			return true
		}
		// The relative URL goes through our signed bundle verifier. Never
		// forward an unversioned download to another repository's latest tag.
		arch := strings.TrimPrefix(r.URL.Path, "/install/axottle-agent-linux-")
		target := nativeagent.ReleasePath + "flow-" + build + "/" + arch + "/looksmm-agent-linux-" + arch
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
		return true
	case "/axottle-assets/provider-icon", "/assets/providers/dhost-su.png", "/assets/providers/qwins-hoster.png":
		serveProviderIcon(w, r)
		return true
	case "/axottle-assets/operations.css":
		flowtools.Styles(w, r)
		return true
	case "/axottle-assets/flow-tools.js":
		flowtools.Script(w, r)
		return true
	}
	if slug, ok := strings.CutPrefix(r.URL.Path, "/selfsteal-preview/"); ok && selfsteal.Files(slug) != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-downloads; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; frame-ancestors 'none'; form-action 'none'; base-uri 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, selfsteal.Files(slug)["index.html"])
		}
		return true
	}
	return false
}
