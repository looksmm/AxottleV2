package core

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/looksmm/AxottleV2-sdk/version"
	"github.com/looksmm/AxottleV2/internal/flowtools"
	"github.com/looksmm/AxottleV2/internal/paneltraffic"
	"github.com/looksmm/AxottleV2/internal/staticui"
)

// Refuse ambiguous paths before a downstream router can canonicalize them.
// Decode nested escapes only for validation; the original URL is forwarded.
func publicPathAllowed(u *url.URL) bool {
	p := u.EscapedPath()
	for i := 0; i < 8; i++ {
		decoded, err := url.PathUnescape(p)
		if err != nil {
			return false
		}
		canonical := path.Clean(decoded)
		if staticui.RetiredRoute(canonical) || canonical == "/_axottle" || strings.HasPrefix(canonical, "/_axottle/") || strings.Contains(decoded, "\\") || strings.Contains(decoded, "//") {
			return false
		}
		for _, segment := range strings.Split(decoded, "/") {
			if segment == "." || segment == ".." {
				return false
			}
		}
		if decoded == p {
			return true
		}
		p = decoded
	}
	return false
}

func (s *Server) serveApplication(w http.ResponseWriter, request *http.Request) {
	// Forward only the scheme and peer already validated by proxyRequest.
	for _, key := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Real-IP", "X-Forwarded-Proto"} {
		request.Header.Del(key)
	}
	request.Header.Set("X-Forwarded-Proto", request.URL.Scheme)
	s.config.Application.ServeHTTP(w, request)
}

func commonAPIRoute(p string) bool {
	return strings.HasPrefix(p, "/api/v1/workspace/") || p == "/api/v1/setup/admin" || p == "/api/v1/setup/status" ||
		p == "/api/v1/auth/login" || p == "/api/v1/auth/totp" || strings.HasPrefix(p, "/api/v1/auth/totp/") ||
		p == "/api/v1/auth/accounts" || strings.HasPrefix(p, "/api/v1/auth/accounts/")
}

func (s *Server) servePanelTraffic(w http.ResponseWriter, r, request *http.Request) bool {
	if r.URL.Path != paneltraffic.Path && r.URL.Path != paneltraffic.SecurityPath {
		return false
	}
	w.Header().Set("Cache-Control", "private, no-store")
	security := r.URL.Path == paneltraffic.SecurityPath
	if r.Method != http.MethodGet && !(security && (r.Method == http.MethodPut || r.Method == http.MethodPatch)) {
		allow := "GET"
		if security {
			allow = "GET, PUT, PATCH"
		}
		w.Header().Set("Allow", allow)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return true
	}
	if s.engine != nil {
		if err, _ := s.compatible(request.Context()); err != nil || s.sourceBoundary != nil && s.sourceBoundary.Blocked() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
	}
	// Aggregate data spans all projects. Never grant this via a project role.
	if !flowtools.IsBootstrap(request, s.readJSON) {
		w.WriteHeader(http.StatusForbidden)
		return true
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if security {
		s.security.ServeHTTP(w, request)
		return true
	}
	_ = json.NewEncoder(w).Encode(s.traffic.Snapshot())
	return true
}

func (s *Server) serveHealth(w http.ResponseWriter, r *http.Request) {
	err, database := s.readiness(r.Context())
	code, status := http.StatusOK, "ok"
	if database {
		code, status = http.StatusServiceUnavailable, "database_unavailable"
	}
	if err != nil && code == http.StatusOK {
		code, status = http.StatusServiceUnavailable, "engine_unavailable"
	}
	if code == http.StatusOK && s.apiPlane != nil && s.apiPlane.FranchisesUnavailable() {
		code, status = http.StatusServiceUnavailable, "franchises_unavailable"
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		// Updaters installed before 1.0.0 check "version" against the Engine base.
		"status": status, "version": s.config.Version, "component": "axottle",
		"product_version":   version.Current(),
		"engine_configured": s.engine != nil,
		"native_engine":     s.apiPlane != nil,
	})
}
