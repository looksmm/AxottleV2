package core

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/applyreceipt"
	"github.com/looksmm/AxottleV2-sdk/nodediag"
	"github.com/looksmm/AxottleV2/internal/flowtools"
	"github.com/looksmm/AxottleV2/internal/franchise"
	"github.com/looksmm/AxottleV2/internal/geoassets"
	"github.com/looksmm/AxottleV2/internal/statuspage"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

func (s *Server) serveSourceEngine(w http.ResponseWriter, r, request *http.Request) {
	// The panel and its signed update channel belong to Core in both modes.
	root, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	ui := root != "api" && root != "agent" && root != "install"
	if s.config.SourceUI != nil && (ui || strings.HasPrefix(r.URL.Path, "/api/v1/panel/")) {
		w.Header().Set("Cache-Control", "no-store")
		if err, _ := s.compatible(r.Context()); err != nil || s.sourceBoundary.Blocked() {
			w.Header().Set("Retry-After", "2")
			http.Error(w, "Axottle engine is not ready", http.StatusServiceUnavailable)
			return
		}
		if ui {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			s.config.SourceUI.ServeHTTP(w, r)
			return
		}
		if flowtools.PanelRoute(w, request, s.readJSON) {
			return
		}
	}
	s.proxy.ServeHTTP(w, request)
}

func (s *Server) serveNativeRoutes(w http.ResponseWriter, r, request *http.Request) bool {
	if s.engine == nil && s.apiPlane != nil {
		if id, ok := strings.CutPrefix(r.URL.Path, "/franchise-hooks/remnawave/"); ok {
			s.apiPlane.FranchiseDeviceHook(w, request, id)
			return true
		}
		if strings.HasPrefix(r.URL.Path, "/franchise-store/banner/") || r.URL.Path == "/franchise-store/account" || r.URL.Path == "/franchise-store/domains" || r.URL.Path == "/franchise-store/theme" || r.URL.Path == "/franchise-store/shop" {
			s.apiPlane.FranchiseStore(w, request)
			return true
		}
		if strings.HasPrefix(r.URL.Path, "/agent/v1/franchises/") {
			s.apiPlane.HandleFranchiseAgent(w, request)
			return true
		}
		if franchise.Asset(w, request) || geoassets.AdminAsset(w, request) || statuspage.AdminAsset(w, request) || subpage.Asset(w, request) {
			return true
		}
		if strings.HasPrefix(r.URL.Path, "/routing/") {
			geoassets.Public(w, request, s.database)
			return true
		}
		if strings.HasPrefix(r.URL.Path, "/status/") {
			s.apiPlane.StatusPages.Public(w, request)
			return true
		}
	}
	if s.agentPlane != nil && strings.HasPrefix(r.URL.Path, "/agent/v1/") {
		if r.URL.Path == "/agent/v1/tasks/poll" {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(45 * time.Second))
		}
		if s.agentPlane.Handle(w, request) {
			return true
		}
	}
	if s.engine == nil && (r.URL.Path == "/api/v1/backup-restore/status" || strings.HasPrefix(r.URL.Path, "/api/v1/backups/")) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "backup service unavailable"})
		return true
	}
	if s.config.Application != nil && (commonAPIRoute(r.URL.Path) || s.engine == nil && s.database != nil && r.URL.Path == "/api/v1/auth/providers") {
		s.serveApplication(w, request)
		return true
	}
	hasBackend := s.engine != nil || s.database != nil
	// The Settings card and the updater share the signed fork channel.
	if hasBackend && strings.HasPrefix(r.URL.Path, "/api/v1/panel/") && flowtools.PanelRoute(w, request, s.readJSON) {
		return true
	}
	if s.apiPlane != nil && strings.HasPrefix(r.URL.Path, "/api/v1/") {
		if strings.HasSuffix(r.URL.Path, "/tasks/sync") || r.URL.Path == "/api/v1/subscription-page/server" {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(3 * time.Minute))
		}
		if s.apiPlane.Handle(w, request) {
			return true
		}
	}
	if hasBackend && s.serveAgentPolicyRoutes(w, r, request) {
		return true
	}
	if s.engine != nil && strings.HasPrefix(r.URL.Path, "/api/v1/connection-units/") {
		if rest, ok := strings.CutPrefix(r.URL.Path, "/api/v1/connection-units/"); ok {
			parts := strings.Split(rest, "/")
			if len(parts) >= 2 && len(parts) <= 3 && parts[1] == "xray-json" {
				rewritten := request.Clone(request.Context())
				u := *request.URL
				if len(parts) == 2 {
					u.Path = "/api/v1/flow-tools/xray-json/" + parts[0]
				} else {
					u.Path = "/api/v1/flow-tools/xray-json/" + parts[0] + "/" + parts[2]
				}
				rewritten.URL = &u
				flowtools.PointJSON(w, rewritten, s.readJSON, s.pointJSON)
				return true
			}
		}
	}
	if hasBackend && strings.HasPrefix(r.URL.Path, "/api/v1/flow-tools/") {
		s.serveFlowToolsRoute(w, r, request)
		return true
	}
	if strings.HasPrefix(r.URL.Path, "/api/v1/node-diagnostics/") {
		s.serveNodeDiagnostics(w, r, request)
		return true
	}
	return false
}

func (s *Server) serveAgentPolicyRoutes(w http.ResponseWriter, r, request *http.Request) bool {
	switch {
	case strings.HasPrefix(r.URL.Path, "/agent-policy/v1/listener-worker/"):
		s.listenerWorkers.Serve(w, request, s.listenerWorkerIdentity)
		return true
	case strings.HasPrefix(r.URL.Path, "/agent-policy/v1/local-reality/"):
		s.localReality.Agent(w, request, flowtools.RegionVerifier(s.database))
		return true
	case strings.HasPrefix(r.URL.Path, "/api/v1/flow-tools/local-reality/"):
		s.localReality.Panel(w, request, s.readJSON)
		return true
	case strings.HasPrefix(r.URL.Path, "/agent-policy/v1/region/"):
		if s.apiPlane != nil && s.apiPlane.HandleRegionAgent(w, request) {
			return true
		}
		s.regionChecks.Agent(w, request, flowtools.RegionVerifier(s.database))
		return true
	case strings.HasPrefix(r.URL.Path, "/api/v1/flow-tools/region/"):
		s.regionChecks.Panel(w, request, s.readJSON)
		return true
	case strings.HasPrefix(r.URL.Path, "/agent-policy/v1/"), strings.HasPrefix(r.URL.Path, "/api/v1/flow-tools/agent-policy/"):
		s.agentPolicies.Serve(w, request, s.readJSON)
		return true
	}
	return false
}

func (s *Server) serveFlowToolsRoute(w http.ResponseWriter, r, request *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/v1/flow-tools/client-delivery/") {
		s.localReality.ClientDelivery(w, request, s.readJSON)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/v1/flow-tools/managed-sites/") {
		s.localReality.ManagedSite(w, request, s.readJSON)
		return
	}
	if r.URL.Path == "/api/v1/flow-tools/node-directory" {
		flowtools.NodeDirectory(w, request, s.readJSON, s.database)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/v1/flow-tools/apply-outcome/") {
		var receipt applyreceipt.Reader
		if s.engine != nil {
			receipt = s.engine.ApplyReceipt
		} else if s.database != nil {
			receipt = applyreceipt.Store(s.database)
		}
		flowtools.ApplyOutcome(w, request, s.readJSON, receipt)
		return
	}
	if s.engine != nil && strings.HasPrefix(r.URL.Path, "/api/v1/flow-tools/xray-json/") {
		flowtools.PointJSON(w, request, s.readJSON, s.pointJSON)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/v1/flow-tools/configurator/") {
		flowtools.FlowConfigurator(w, request, s.readJSON, s.database)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/v1/flow-tools/links/") {
		flowtools.Link(w, request, s.readJSON)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/v1/flow-tools/transit-dns/") {
		flowtools.TransitDNS(w, request, s.readJSON)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/v1/flow-tools/site-access/") {
		flowtools.SiteAccess(w, request, s.readJSON)
		return
	}
	if r.URL.Path == "/api/v1/flow-tools/update" {
		flowtools.Update(w, request, s.readJSON)
		return
	}
	http.NotFound(w, r)
}

func (s *Server) serveNodeDiagnostics(w http.ResponseWriter, r, request *http.Request) {
	if s.engine == nil && s.database == nil {
		http.Error(w, "Diagnostics require a connected Engine", http.StatusServiceUnavailable)
		return
	}
	if s.engine != nil {
		if err, _ := s.compatible(r.Context()); err != nil {
			w.Header().Set("X-Axottle-Gateway-Stage", "engine-identity")
			http.Error(w, "Axottle engine is unavailable or incompatible", http.StatusServiceUnavailable)
			return
		}
	}
	if node, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/node-diagnostics/nodes/"), "/site-publication"); ok {
		nodediag.PublishSite(w, request, node, s.readJSON, s.postJSON)
		return
	}
	if node, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/node-diagnostics/nodes/"), "/site-check"); ok {
		nodediag.CheckSite(w, request, node, s.readJSON)
		return
	}
	if !nodediag.Prepare(w, request) {
		return
	}
	if s.engine != nil {
		s.engine.ProjectedProxy(nodediag.Project).ServeHTTP(w, request)
		return
	}
	http.NotFound(w, r)
}

func (s *Server) serveStandaloneFallback(w http.ResponseWriter, r, request *http.Request) {
	if s.staticUI != nil && !strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/agent/") {
		s.staticUI.ServeHTTP(w, request)
		return
	}
	if s.config.Application != nil {
		s.serveApplication(w, request)
		return
	}
	if (s.apiPlane != nil || s.agentPlane != nil) && (strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/agent/")) {
		log.Printf("[native-engine] unhandled %s %s", r.Method, r.URL.Path)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Axottle-Engine", "native-go")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not found"}`))
		return
	}
	http.Error(w, "Axottle core is running; the engine is not configured", http.StatusServiceUnavailable)
}
