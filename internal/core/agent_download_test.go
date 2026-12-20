package core

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-sdk/version"
	"github.com/looksmm/AxottleV2/internal/flowtools"
	"github.com/looksmm/AxottleV2/packaging/nativeagent"
)

func TestAgentDownloadsRequirePinnedBuild(t *testing.T) {
	oldBuild, oldCommit := flowtools.Build, version.Commit
	t.Cleanup(func() { flowtools.Build, version.Commit = oldBuild, oldCommit })
	s := Server{}
	serve := func(method, name string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(method, "/install/"+name, nil))
		return w
	}
	for _, pair := range [][2]string{{"dev", "unknown"}, {"9", "unknown"}, {"dev", strings.Repeat("a", 40)}} {
		flowtools.Build, version.Commit = pair[0], pair[1]
		s.agentReleases = nativeagent.ReleaseFiles(flowtools.AgentBuild())
		for _, name := range []string{"axottle-agent-linux-amd64", "axottle-agent-linux-arm64", "axottle-agent-schedule.sh", "axottle-agent.sh", "looksmm-agent.sh"} {
			for _, method := range []string{"GET", "HEAD"} {
				w := serve(method, name)
				if w.Code != http.StatusServiceUnavailable || w.Header().Get("Location") != "" || w.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("%s %s: %d %v", method, name, w.Code, w.Header())
				}
			}
			if w := serve("POST", name); w.Code != http.StatusMethodNotAllowed {
				t.Fatalf("POST %s: %d", name, w.Code)
			}
		}
	}
	flowtools.Build, version.Commit = "42", strings.Repeat("a", 40)
	s.agentReleases = nativeagent.ReleaseFiles(flowtools.AgentBuild())
	for _, arch := range []string{"amd64", "arm64"} {
		w := serve("GET", "axottle-agent-linux-"+arch)
		want := nativeagent.ReleasePath + "flow-42/" + arch + "/looksmm-agent-linux-" + arch
		if w.Code != http.StatusTemporaryRedirect || w.Header().Get("Location") != want {
			t.Fatalf("expected the local verified release: %d %v", w.Code, w.Header())
		}
	}
}
