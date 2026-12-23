package core

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/enginebridge"
	"github.com/looksmm/AxottleV2-sdk/nodediag"
	"github.com/looksmm/AxottleV2/internal/flowtools"
)

func (s *Server) serveEngineProxy(w http.ResponseWriter, r, request *http.Request) {
	err, _ := s.compatible(r.Context())
	apply := enginebridge.IsFlowApply(request)
	if err != nil && (flowtools.Document(request) || flowPageRead(request)) && transientIdentityError(err) {
		// A freshly restarted Engine may not have bound its Unix socket yet.
		// Retry only the handshake. The page request has not been forwarded.
		select {
		case <-time.After(1100 * time.Millisecond):
			err, _ = s.compatible(request.Context())
		case <-request.Context().Done():
			return
		}
		if transientIdentityError(err) {
			w.Header().Set("Retry-After", "2")
		}
	}
	if apply && errors.Is(err, context.DeadlineExceeded) {
		// Only the read-only identity check is retried, before dispatch.
		select {
		case <-time.After(time.Second):
			err, _ = s.readiness(r.Context())
		case <-r.Context().Done():
			return
		}
	}
	if err != nil {
		if apply {
			w.Header().Set("X-Axottle-Apply-State", "not-forwarded")
			log.Printf("flow apply not forwarded: Engine readiness: %v", err)
		}
		w.Header().Set("X-Axottle-Gateway-Stage", "engine-identity")
		http.Error(w, "Axottle engine is unavailable or incompatible", http.StatusServiceUnavailable)
		return
	}
	if isBadgeRead(request) {
		request.Header.Del(healthPollHeader)
		s.serveHealthPoll(w, request)
		return
	}
	if s.listenerWorkers.Poll(request) {
		request.Header.Set("Accept-Encoding", "identity")
		s.engine.ProjectedProxy(func(resp *http.Response) error { return s.listenerWorkers.Forward(request, resp) }).ServeHTTP(w, request)
		return
	}
	if node := nodediag.AddressInventoryNode(request); node != "" {
		requireFullResponse(request)
		s.engine.ProjectedProxy(func(resp *http.Response) error {
			return nodediag.ProjectAddressInventory(node, resp)
		}).ServeHTTP(w, request)
		return
	}
	if nodediag.TaskView(request) {
		requireFullResponse(request)
		s.engine.ProjectedProxy(nodediag.TaskHistory).ServeHTTP(w, request)
		return
	}
	if apply {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(9 * time.Minute))
		fallback := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
			if req.Header.Get(flowtools.LocalProofHeader) != "" {
				s.localReality.Apply(rw, req, s.readJSON, s.proxy)
				return
			}
			if s.localReality.ApplyPreview(rw, req, s.readJSON, s.proxy) {
				return
			}
			s.proxy.ServeHTTP(rw, req)
		})
		s.localReality.SharedTransitApply(w, request, s.readJSON, fallback)
		return
	}
	if flowtools.CompileResource(request) != "" {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(4 * time.Minute))
		requireFullResponse(request)
		if s.localReality.DirectCompile(w, request, s.readJSON) {
			return
		}
		s.engine.ProjectedProxy(func(resp *http.Response) error {
			return s.localReality.CompileResponse(request, resp, s.readJSON)
		}).ServeHTTP(w, request)
		return
	}
	if request.Method == http.MethodPost && request.URL.Path == "/api/v1/nodes" {
		flowtools.AdjustNewNodeInstallRequest(request)
	}
	if taskID := flowtools.AgentTaskResultID(request); taskID != "" && s.database != nil {
		s.engine.ProjectedProxy(func(resp *http.Response) error {
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				go func(db *sql.DB, id string) {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					flowtools.SyncCertStatusForTask(ctx, db, id)
				}(s.database, taskID)
			}
			return nil
		}).ServeHTTP(w, request)
		return
	}
	if existing := nodediag.ExistingNode(request); existing != "" {
		s.engine.ProjectedProxy(func(resp *http.Response) error {
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				nodediag.FollowExisting(request, existing, s.engine.ReadJSON, s.engine.PostJSON)
			}
			return nil
		}).ServeHTTP(w, request)
		return
	}
	node, deployment := nodediag.InstallNode(request), nodediag.InstallDeployment(request)
	if node != "" || deployment != "" {
		request.Header.Set("Accept-Encoding", "identity")
		started := time.Now()
		s.engine.ProjectedProxy(func(resp *http.Response) error {
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				if node == "" {
					node = nodediag.DeploymentNode(request, deployment, s.engine.ReadJSON)
				}
				if node != "" {
					resp.Header.Set("X-Axottle-Site-Node", node)
					nodediag.FollowInstall(request, node, nodediag.ScheduledSiteTask(resp), started, s.engine.ReadJSON, s.engine.PostEmptyJSON, s.engine.PostJSON)
				}
			}
			return nil
		}).ServeHTTP(w, request)
		return
	}
	if request.Method == http.MethodGet && providerChunk(request.URL.Path) {
		stripProxyConditionalHeaders(request)
		s.engine.ProjectedProxy(projectProviderChunk).ServeHTTP(w, request)
		return
	}
	if flowtools.Document(request) {
		wantGzip := flowtools.AcceptsGzip(request)
		stripProxyConditionalHeaders(request)
		s.engine.ProjectedProxy(flowtools.InjectEncoded(wantGzip)).ServeHTTP(w, request)
		return
	}
	if request.Method == http.MethodDelete {
		parts := strings.Split(strings.Trim(request.URL.Path, "/"), "/")
		if len(parts) >= 4 && parts[0] == "api" && parts[1] == "v1" && ((parts[2] == "nodes" && (len(parts) == 4 || len(parts) == 5 && parts[4] == "agent")) || (parts[2] == "projects" && len(parts) == 4)) {
			s.engine.ProjectedProxy(func(resp *http.Response) error {
				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					if parts[2] == "projects" {
						s.agentPolicies.Revoke(parts[3], "")
					} else {
						s.agentPolicies.Revoke(request.Header.Get("X-Axottle-Project"), parts[3])
					}
				}
				return nil
			}).ServeHTTP(w, request)
			return
		}
	}
	if flowtools.GraphWrite(w, request, s.engine.ReadJSON, s.proxy) {
		return
	}
	s.proxy.ServeHTTP(w, request)
}

func stripProxyConditionalHeaders(r *http.Request) {
	r.Header.Set("Accept-Encoding", "identity")
	r.Header.Del("If-None-Match")
	r.Header.Del("If-Modified-Since")
}

func requireFullResponse(r *http.Request) {
	stripProxyConditionalHeaders(r)
	r.Header.Del("Range")
}
