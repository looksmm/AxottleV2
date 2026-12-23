// Package core is the independently buildable open Axottle entry point.
package core

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2-engine/applyreceipt"
	"github.com/looksmm/AxottleV2-engine/enginebridge"
	"github.com/looksmm/AxottleV2-engine/runtime/auth"
	"github.com/looksmm/AxottleV2-engine/runtime/authhttp"
	"github.com/looksmm/AxottleV2-engine/runtime/availabilitystore"
	"github.com/looksmm/AxottleV2-engine/runtime/coredata"
	"github.com/looksmm/AxottleV2-engine/runtime/pointjson"
	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2-sdk/nodediag"
	"github.com/looksmm/AxottleV2/internal/flowtools"
	"github.com/looksmm/AxottleV2/internal/geoassets"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
	"github.com/looksmm/AxottleV2/internal/paneltraffic"
	"github.com/looksmm/AxottleV2/internal/regionprobe"
	"github.com/looksmm/AxottleV2/packaging/nativeagent"
)

type Config struct {
	SecurityDir    string
	Secrets        *secretstore.Service
	SourceEngine   bool
	SourceUI       http.Handler
	Version        string
	EngineSocket   string
	DatabaseURL    string
	StaticUIDir    string
	TrustedProxies []string
	Application    http.Handler
	Readiness      func(context.Context) error
}

type Server struct {
	security          *paneltraffic.Center
	stopSecurity      context.CancelFunc
	securityDone      chan struct{}
	traffic           *paneltraffic.Monitor
	sourceBoundary    *auth.CredentialBoundaryFile
	healthPolls       healthPolls
	config            Config
	engine            *enginebridge.Client
	proxy             http.Handler
	trustedProxies    []netip.Prefix
	probeMu           sync.Mutex
	statusMu          sync.Mutex
	statusUntil       time.Time
	statusErr         error
	statusDatabase    bool
	verifiedSocket    os.FileInfo
	verifiedUntil     time.Time
	regionChecks      flowtools.RegionChecks
	localReality      flowtools.LocalReality
	listenerWorkers   nodediag.ListenerWorkers
	agentPolicies     flowtools.AgentPolicies
	agentReleases     http.Handler
	pointJSON         *pointjson.Service
	database          *sql.DB
	agentPlane        *nativeengine.AgentPlane
	apiPlane          *nativeengine.APIPlane
	staticUI          *staticUIHandler
	maintenanceCancel context.CancelFunc
}

func New(cfg Config) (*Server, error) {
	if strings.TrimSpace(cfg.Version) == "" {
		return nil, fmt.Errorf("core version is required")
	}
	if cfg.SourceEngine && cfg.EngineSocket == "" {
		return nil, fmt.Errorf("source Engine requires a private socket")
	}
	s := &Server{config: cfg, traffic: paneltraffic.New()}
	dataDir := os.Getenv("AXOTTLE_DATA_DIR")
	if dataDir == "" {
		dataDir = "./data"
	}
	if cfg.SourceEngine && cfg.SourceUI != nil {
		s.sourceBoundary = auth.NewCredentialBoundaryFile(dataDir)
	}
	s.agentPolicies.Dir = filepath.Join(dataDir, "fork-agent-policies")
	s.agentReleases = nativeagent.ReleaseFiles(flowtools.AgentBuild())
	var err error
	s.trustedProxies, err = parseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		return nil, err
	}
	if cfg.EngineSocket != "" {
		client, err := enginebridge.NewClient(cfg.EngineSocket)
		if err != nil {
			return nil, err
		}
		s.engine, s.proxy = client, client.Proxy()
		s.localReality.PostTask = client.PostJSON
	}
	if !cfg.SourceEngine && cfg.DatabaseURL != "" {
		if err := s.initNativeEngine(cfg); err != nil {
			if s.engine != nil {
				s.engine.Close()
			}
			return nil, err
		}
	}
	if cfg.StaticUIDir != "" {
		s.staticUI = newStaticUIHandler(cfg.StaticUIDir)
		if s.staticUI != nil {
			s.staticUI.geoDirect = s.engine == nil && s.apiPlane != nil
		}
	}
	if cfg.SecurityDir != "" {
		s.security = paneltraffic.OpenCenter(s.traffic, cfg.SecurityDir, os.Getenv("AXOTTLE_SECURITY_BOT_TOKEN"), os.Getenv("AXOTTLE_SECURITY_CHAT_ID"))
		if s.agentPlane != nil {
			s.security.Recovery = s.agentPlane
		}
		ctx, cancel := context.WithCancel(context.Background())
		s.stopSecurity, s.securityDone = cancel, make(chan struct{})
		go func() {
			defer close(s.securityDone)
			s.security.Run(ctx)
		}()
	}
	return s, nil
}

func (s *Server) initNativeEngine(cfg Config) error {
	var err error
	s.database, err = sql.Open("pgx", cfg.DatabaseURL)
	if err != nil {
		return err
	}
	s.database.SetMaxOpenConns(12)
	s.database.SetMaxIdleConns(3)
	s.database.SetConnMaxIdleTime(2 * time.Minute)
	s.localReality.Database = s.database
	s.localReality.Secrets = cfg.Secrets
	s.pointJSON = pointjson.New(s.database, cfg.Secrets)
	s.agentPlane = nativeengine.NewAgentPlane(s.database, func(ctx context.Context, taskID, kind, status string) {
		if status == "succeeded" && kind == "cert.issue" {
			flowtools.SyncCertStatusForTask(ctx, s.database, taskID)
		}
	})
	s.agentPlane.Secrets = cfg.Secrets
	s.agentPlane.RegisterNative = s.agentPolicies.RegisterNative
	mCtx, mCancel := context.WithCancel(context.Background())
	s.maintenanceCancel = mCancel
	s.agentPlane.StartMaintenance(mCtx)
	s.apiPlane = nativeengine.NewAPIPlane(s.database, s.agentPlane)
	s.apiPlane.Workspace, _ = cfg.Application.(coredata.WorkspaceRuntime)
	s.apiPlane.Secrets = cfg.Secrets
	s.apiPlane.FlowRemoval = s.localReality.RemoveFlow
	s.apiPlane.HasEngine = s.engine != nil
	if s.engine == nil {
		s.apiPlane.PointJSON = s.pointJSON
		s.apiPlane.Commands = flowtools.NativeCommands{Service: &s.localReality, Read: s.readJSON}
		build, revision := flowtools.AgentBuild()
		s.apiPlane.StartNodeInstalls(mCtx, os.Getenv("AXOTTLE_PUBLIC_URL"), build, revision)
		s.apiPlane.StartFranchises(mCtx)
		s.apiPlane.StartDeliveryAgent(mCtx)
		s.apiPlane.StatusPages.Start(mCtx)
		geoassets.StartClientUpdates(mCtx, s.database)
		regionprobe.Service{DB: s.database, Vault: cfg.Secrets}.Start(mCtx)
		s.localReality.WakeAvailability = s.agentPlane.NotifyTarget
		availabilitystore.Worker{DB: s.database, Wake: s.agentPlane.NotifyTarget}.Start(mCtx)
	}
	s.apiPlane.RolloutPolicy = &s.agentPolicies
	s.agentPolicies.Database = s.database
	s.agentPolicies.Rollout = s.apiPlane.PollRollout
	s.localReality.ReadTask = s.readJSON
	s.localReality.PostTask = s.postJSON
	if s.engine != nil {
		s.engine.ApplyReceipt = applyreceipt.Store(s.database)
		s.engine.ApplyFailure = applyreceipt.FailureStore(s.database)
		s.engine.ActiveVersion = applyreceipt.ActiveVersionStore(s.database)
	}
	go func(db *sql.DB) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		flowtools.HealRecentCertStatuses(ctx, db)
	}(s.database)
	return nil
}

func (s *Server) Close() {
	if s.stopSecurity != nil {
		s.stopSecurity()
		<-s.securityDone
	}
	if s.maintenanceCancel != nil {
		s.maintenanceCancel()
	}
	s.pointJSON.Close()
	if s.database != nil {
		s.database.Close()
	}
	if s.engine != nil {
		s.engine.Close()
	}
}

func (s *Server) readJSON(r *http.Request, path string, out any) int {
	if s.apiPlane != nil {
		if code, ok := s.apiPlane.TryReadJSON(r, path, out); ok {
			return code
		}
	}
	if s.engine != nil {
		return s.engine.ReadJSON(r, path, out)
	}
	return http.StatusServiceUnavailable
}

func (s *Server) postJSON(r *http.Request, path string, body, out any) int {
	if s.apiPlane != nil {
		if code, ok := s.apiPlane.TryPostJSON(r, path, body, out); ok {
			return code
		}
	}
	if s.engine != nil {
		return s.engine.PostJSON(r, path, body, out)
	}
	return http.StatusServiceUnavailable
}

// HasActiveApply reports whether any proxied Flow apply is currently in flight.
func (s *Server) HasActiveApply() bool {
	return s.engine != nil && s.engine.HasActiveApply()
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	request := s.proxyRequest(r)
	authhttp.SecurityHeaders(w, request.URL.Scheme == "https")
	s.traffic.Serve(w, r, request, s.serveRequest)
}

func (s *Server) serveRequest(w http.ResponseWriter, r, request *http.Request) {
	// Internal routes are only reachable over the engine's socket, never via
	// the public proxy, including unrecognised future internal endpoints.
	// Fail closed if an old tab still requests deletion of a rented VPS.
	// Never forward this option to a paired Engine or silently remove just the node.
	if !publicPathAllowed(r.URL) || (r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/nodes/") && r.URL.Query().Has("provider")) {
		http.NotFound(w, r)
		return
	}
	if s.servePanelTraffic(w, r, request) {
		return
	}
	if r.URL.Path == "/health" || r.URL.Path == "/api/v1/core/status" {
		s.serveHealth(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions &&
		strings.HasPrefix(r.URL.Path, "/api/v1/") && r.URL.Path != "/api/v1/client-events" {
		s.healthPolls.invalidate()
		defer s.healthPolls.invalidate()
	}
	if s.config.SourceEngine {
		s.serveSourceEngine(w, r, request)
		return
	}
	if s.serveInstallAndAssets(w, r) {
		return
	}
	if s.serveNativeRoutes(w, r, request) {
		return
	}
	if s.engine == nil {
		s.serveStandaloneFallback(w, r, request)
		return
	}
	s.serveEngineProxy(w, r, request)
}

func (s *Server) RunAccountSchedule(ctx context.Context) { s.apiPlane.RunAccountSchedule(ctx) }
