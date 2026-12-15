package nativeagent

import (
	"archive/tar"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
)

const ReleasePath = "/install/agent-releases/"

// Expose only the four public artifacts for the current signed release.
// The same verifier as SSH installation caches at most one bundle per arch.
func ReleaseFiles(build, revision string) http.Handler {
	return releaseFiles(build, SSHBundle(build, revision))
}

func releaseFiles(build string, source func(context.Context, string) (io.Reader, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		rest, ok := strings.CutPrefix(r.URL.Path, ReleasePath+"flow-"+build+"/")
		arch, name, found := strings.Cut(rest, "/")
		if !ok || !found || !sequence.MatchString(build) || (arch != "amd64" && arch != "arm64") || r.URL.RawQuery != "" || r.URL.RawPath != "" {
			http.NotFound(w, r)
			return
		}
		switch name {
		case "fork-manifest.json", "fork-manifest.sig", "looksmm-node-tools.sh", "looksmm-agent-linux-" + arch:
		default:
			http.NotFound(w, r)
			return
		}
		reader, err := source(r.Context(), arch)
		if err == nil {
			tr := tar.NewReader(reader)
			for {
				h, err := tr.Next()
				if err != nil {
					break
				}
				if h.Name != name || h.Typeflag != tar.TypeReg {
					continue
				}
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Length", strconv.FormatInt(h.Size, 10))
				w.Header().Set("X-Content-Type-Options", "nosniff")
				w.Header().Set("Cache-Control", "public, max-age=3600")
				if r.Method == http.MethodGet {
					_, _ = io.Copy(w, tr)
				}
				return
			}
		}
		http.Error(w, "Signed agent release unavailable", http.StatusServiceUnavailable)
	})
}
