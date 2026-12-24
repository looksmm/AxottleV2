package nativeengine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/enrollment"
	"github.com/looksmm/AxottleV2-engine/runtime/healthstore"
	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2-sdk/agenttasks"
	"golang.org/x/crypto/bcrypt"
)

var (
	agentIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	enrollTokenRe  = regexp.MustCompile(`^axe_[A-Za-z0-9_-]{24,192}$`)
)

// TaskCompletedHook is invoked asynchronously after an agent finishes a task.
type TaskCompletedHook func(ctx context.Context, taskID, kind, status string)

// AgentIdentity describes an authenticated agent from the agents table.
type AgentIdentity struct {
	ID                    string
	NodeID                string
	Role                  string
	RemnawaveConnectionID string
	VerifiedAt            time.Time
	credentialHash        string // Bind the cache entry to this enrollment even if the agent ID is reused.
}

// AgentPlane natively serves all /agent/v1/* endpoints directly against Postgres,
// removing the closed Axottle Engine from the agent heartbeat, telemetry, enrollment,
// and task-queue hot path.
type AgentPlane struct {
	Secrets         *secretstore.Service
	db              *sql.DB
	onTaskCompleted TaskCompletedHook
	RegisterNative  func(project, node, id, prefix, version string) error

	mu        sync.RWMutex
	authCache map[[32]byte]AgentIdentity

	waitMu      sync.Mutex
	waiters     map[string][]chan struct{}
	taskDoneMu  sync.Mutex
	taskDone    map[string][]chan struct{}
	installKeys sync.Map // task ID -> installKey, held only while the recipe is running
}

// NewAgentPlane creates a native /agent/v1/* handler backed by Postgres.
func NewAgentPlane(db *sql.DB, onTaskCompleted TaskCompletedHook) *AgentPlane {
	if db == nil {
		return nil
	}
	return &AgentPlane{
		db:              db,
		onTaskCompleted: onTaskCompleted,
		authCache:       make(map[[32]byte]AgentIdentity),
		waiters:         make(map[string][]chan struct{}),
		taskDone:        make(map[string][]chan struct{}),
	}
}

// StartMaintenance runs lightweight periodic housekeeping (marking stale agents
// offline and trimming old metrics) until ctx is cancelled.
func (p *AgentPlane) StartMaintenance(ctx context.Context) {
	if p == nil || p.db == nil {
		return
	}
	go p.runAbuseMonitor(ctx)
	go p.runSecurityMonitor(ctx)
	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		var lastPrune time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				mCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				_, _ = p.db.ExecContext(mCtx, `
					UPDATE agents
					SET status = 'offline', updated_at = now()
					WHERE status = 'online' AND last_heartbeat_at < now() - interval '3 minutes'`)
				_, _ = p.db.ExecContext(mCtx, `
					UPDATE node_current_status ncs
					SET agent_status = 'offline', updated_at = now()
					FROM agents a
					WHERE a.node_id = ncs.node_id AND a.status = 'offline' AND ncs.agent_status = 'online'`)
				if _, err := p.db.ExecContext(mCtx, cancelExpiredRoles); err != nil && mCtx.Err() == nil {
					log.Print("native-agent: delivery task cleanup deferred")
				}
				if err := settleHealthTasks(mCtx, p.db, ""); err != nil && mCtx.Err() == nil {
					log.Printf("native-agent: reconcile health actions: %v", err)
				}
				if lastPrune.IsZero() || now.Sub(lastPrune) >= time.Hour {
					if err := pruneMetrics(mCtx, p.db); err == nil {
						lastPrune = now
					} else if mCtx.Err() == nil {
						log.Print("native-agent: metrics pruning deferred")
					}
				}
				cancel()
			}
		}
	}()
}

// NotifyTarget wakes any agent currently long-polling for tasks on targetKey
// (node_id or remnawave_connection_id).
func (p *AgentPlane) NotifyTarget(targetKey string) {
	if p == nil || targetKey == "" {
		return
	}
	p.waitMu.Lock()
	chans := p.waiters[targetKey]
	delete(p.waiters, targetKey)
	p.waitMu.Unlock()
	for _, ch := range chans {
		close(ch)
	}
}

// SubscribeTaskDone returns a channel that closes as soon as taskID completes.
func (p *AgentPlane) SubscribeTaskDone(taskID string) (chan struct{}, func()) {
	ch := make(chan struct{})
	p.taskDoneMu.Lock()
	p.taskDone[taskID] = append(p.taskDone[taskID], ch)
	p.taskDoneMu.Unlock()
	return ch, func() {
		p.taskDoneMu.Lock()
		defer p.taskDoneMu.Unlock()
		list := p.taskDone[taskID]
		for i, c := range list {
			if c == ch {
				list = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(list) == 0 {
			delete(p.taskDone, taskID)
		} else {
			p.taskDone[taskID] = list
		}
	}
}

func (p *AgentPlane) notifyTaskDone(taskID string) {
	p.taskDoneMu.Lock()
	chans := p.taskDone[taskID]
	delete(p.taskDone, taskID)
	p.taskDoneMu.Unlock()
	for _, ch := range chans {
		close(ch)
	}
}

func (p *AgentPlane) subscribeTarget(targetKey string) (chan struct{}, func()) {
	ch := make(chan struct{})
	p.waitMu.Lock()
	p.waiters[targetKey] = append(p.waiters[targetKey], ch)
	p.waitMu.Unlock()
	return ch, func() {
		p.waitMu.Lock()
		defer p.waitMu.Unlock()
		list := p.waiters[targetKey]
		for i, c := range list {
			if c == ch {
				list = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(list) == 0 {
			delete(p.waiters, targetKey)
		} else {
			p.waiters[targetKey] = list
		}
	}
}

// Handle checks whether r targets a native /agent/v1/* endpoint and serves it.
// Returns true if the request was handled.
func (p *AgentPlane) Handle(w http.ResponseWriter, r *http.Request) bool {
	if p == nil || p.db == nil || !strings.HasPrefix(r.URL.Path, "/agent/v1/") {
		return false
	}
	path := r.URL.Path
	switch {
	case r.Method == http.MethodPost && path == "/agent/v1/enroll":
		p.handleEnroll(w, r)
		return true
	case r.Method == http.MethodPost && path == "/agent/v1/heartbeat":
		p.handleHeartbeat(w, r)
		return true
	case r.Method == http.MethodGet && path == "/agent/v1/tasks/poll":
		p.handleTaskPoll(w, r)
		return true
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/agent/v1/tasks/") && strings.HasSuffix(path, "/result"):
		taskID := strings.TrimSuffix(strings.TrimPrefix(path, "/agent/v1/tasks/"), "/result")
		p.handleTaskResult(w, r, taskID)
		return true
	case r.Method == http.MethodPost && path == "/agent/v1/metrics":
		p.handleMetrics(w, r)
		return true
	case r.Method == http.MethodPost && path == "/agent/v1/services":
		p.handleServices(w, r)
		return true
	case r.Method == http.MethodPost && path == "/agent/v1/identity":
		p.handleIdentity(w, r)
		return true
	case r.Method == http.MethodGet && path == "/agent/v1/qos-overrides":
		ident, ok := p.authenticate(r)
		if !ok || ident.NodeID == "" {
			writeJSON(w, 401, map[string]string{"error": "node registration required"})
			return true
		}
		writeInventory(w, p.db.QueryRowContext(r.Context(), `SELECT coalesce(jsonb_agg(jsonb_build_object(
            'id',id,'node_id',node_id,'user_uuid',user_uuid,'rate_kbps',rate_kbps,'expires_at',expires_at) ORDER BY id),'[]')
            FROM abuse_qos_overrides WHERE (node_id=$1 OR node_id IS NULL) AND state='active' AND revoked_at IS NULL
            AND (expires_at IS NULL OR expires_at>now())`, ident.NodeID), "overrides")
		return true
	default:
		return false
	}
}

func (p *AgentPlane) authenticate(r *http.Request) (AgentIdentity, bool) {
	ident, status := p.authenticateStatus(r)
	return ident, status == http.StatusOK
}

// Preserve the terminal response for a late task result from a previously
// authenticated agent. Removal must never authorize the cached identity.
func (p *AgentPlane) authenticateStatus(r *http.Request) (AgentIdentity, int) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	token = strings.TrimSpace(token)
	if !ok || len(token) < 16 || len(token) > 256 {
		return AgentIdentity{}, http.StatusUnauthorized
	}
	sum := sha256.Sum256([]byte(token))
	now := time.Now()
	p.mu.RLock()
	cached, found := p.authCache[sum]
	p.mu.RUnlock()
	if found && now.Sub(cached.VerifiedAt) < 90*time.Second {
		// Cache the bcrypt check, not the operator's current choice. Another
		// process may have changed the mode since the last request.
		if cached.NodeID != "" {
			var removed, agentless bool
			err := p.db.QueryRowContext(r.Context(), `SELECT n.status='removed', n.management_mode='agentless'
				FROM nodes n JOIN agents a ON a.node_id=n.id
				WHERE n.id=$1 AND a.id=$2 AND a.auth_token_hash=$3`, cached.NodeID, cached.ID, cached.credentialHash).Scan(&removed, &agentless)
			if err != nil || agentless {
				return AgentIdentity{}, http.StatusUnauthorized
			}
			if removed {
				return AgentIdentity{}, http.StatusGone
			}
		} else {
			// A connection agent has no node row. Keep its enrollment and scope
			// current even when the expensive credential check is cached.
			var current bool
			if err := p.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT FROM agents WHERE id=$1 AND auth_token_hash=$2 AND coalesce(node_id,'')=''
 AND role=$3 AND coalesce(remnawave_connection_id,'')=$4)`, cached.ID, cached.credentialHash, cached.Role, cached.RemnawaveConnectionID).Scan(&current); err != nil || !current {
				return AgentIdentity{}, http.StatusUnauthorized
			}
		}
		return cached, http.StatusOK
	}

	prefix := token[:12]
	rows, err := p.db.QueryContext(r.Context(), `
		SELECT id, coalesce(node_id,''), coalesce(role,'node'), coalesce(remnawave_connection_id,''), auth_token_hash
		FROM agents
		WHERE auth_token_prefix = $1
		  AND NOT EXISTS (SELECT FROM nodes n WHERE n.id=agents.node_id
		                       AND (n.status='removed' OR n.management_mode='agentless'))`, prefix)
	if err != nil {
		return AgentIdentity{}, http.StatusUnauthorized
	}
	defer rows.Close()

	for rows.Next() {
		var id, nodeID, role, connID, hash string
		if rows.Scan(&id, &nodeID, &role, &connID, &hash) != nil {
			continue
		}
		if bcrypt.CompareHashAndPassword([]byte(hash), []byte(token)) == nil {
			ident := AgentIdentity{
				ID:                    id,
				NodeID:                nodeID,
				Role:                  role,
				RemnawaveConnectionID: connID,
				VerifiedAt:            now,
				credentialHash:        hash,
			}
			p.mu.Lock()
			if len(p.authCache) > 2048 {
				clear(p.authCache)
			}
			p.authCache[sum] = ident
			p.mu.Unlock()
			return ident, http.StatusOK
		}
	}
	return AgentIdentity{}, http.StatusUnauthorized
}

func (p *AgentPlane) handleIdentity(w http.ResponseWriter, r *http.Request) {
	if _, ok := p.authenticate(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *AgentPlane) handleEnroll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		EnrollmentToken string         `json:"enrollment_token"`
		Hostname        string         `json:"hostname"`
		Arch            string         `json:"arch"`
		OSFamily        string         `json:"os_family"`
		OSDistro        string         `json:"os_distro"`
		OSVersion       string         `json:"os_version"`
		KernelVersion   string         `json:"kernel_version"`
		AgentVersion    string         `json:"agent_version"`
		Capabilities    map[string]any `json:"capabilities"`
	}
	if err := decodeJSONLimit(r, &req, 64<<10); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid enrollment payload"})
		return
	}
	tok := strings.TrimSpace(req.EnrollmentToken)
	if !enrollTokenRe.MatchString(tok) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid enrollment token"})
		return
	}
	tokSum := sha256.Sum256([]byte(tok))
	tokHash := hex.EncodeToString(tokSum[:])

	ctx := r.Context()
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	defer func() { _ = tx.Rollback() }()

	var tokenID, role, tokenKind string
	var nodeID, connID, invitationProject sql.NullString
	var expiresAt time.Time
	var usedAt, revokedAt sql.NullTime
	err = tx.QueryRowContext(ctx, `
		SELECT id, node_id, coalesce(role,'node'), remnawave_connection_id, coalesce(token_kind,'single'),
		       expires_at, used_at, revoked_at, project_id
		FROM agent_enrollment_tokens
		WHERE token_hash = $1
		FOR UPDATE`, tokHash,
	).Scan(&tokenID, &nodeID, &role, &connID, &tokenKind, &expiresAt, &usedAt, &revokedAt, &invitationProject)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "enrollment token not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "enrollment lookup failed"})
		return
	}
	if revokedAt.Valid || time.Now().UTC().After(expiresAt) || (tokenKind == "single" && usedAt.Valid) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "enrollment token expired or already used"})
		return
	}
	if role == "node" && (!nodeID.Valid || nodeID.String == "") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "enrollment token has no target node"})
		return
	}
	if nodeID.String != "" {
		// Old installations could leave unused invitations behind after removal.
		// Removal locks the node before revoking tokens, so don't wait on it
		// while holding the invitation lock in the opposite order.
		var target string
		err = tx.QueryRowContext(ctx, `SELECT id FROM nodes WHERE id=$1 AND status<>'removed' AND management_mode<>'agentless'
			AND project_id IS NOT DISTINCT FROM $2 FOR UPDATE SKIP LOCKED`, nodeID.String, invitationProject).Scan(&target)
		if err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "enrollment target unavailable"})
			return
		}
	}

	// A cloud-init file is an invitation for one unpaired card. Recheck
	// project ownership on use, including the case where a different installer
	// has already claimed this card since the file was issued.
	batch := strings.HasPrefix(tokenID, enrollment.BatchPrefix)
	if batch {
		var target string
		err = tx.QueryRowContext(ctx, `SELECT n.id FROM nodes n JOIN agent_enrollment_tokens t ON t.project_id=n.project_id AND t.node_id=n.id
 JOIN core_enrollment_batches b ON b.token_id=t.id WHERE t.id=$1 AND n.id=$2 AND n.status NOT IN ('archived','deleted')
 AND n.remnawave_deleted_at IS NULL FOR UPDATE OF n`, tokenID, nodeID.String).Scan(&target)
		if err != nil || role != "node" || tokenKind != "single" {
			writeJSON(w, 409, map[string]string{"error": "enrollment target unavailable"})
			return
		}
	}
	rawAuthToken := "axa_" + randomHex(24)
	authPrefix := rawAuthToken[:12]
	authHashBytes, err := bcrypt.GenerateFromPassword([]byte(rawAuthToken), bcrypt.DefaultCost)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "credential generation failed"})
		return
	}
	authHash := string(authHashBytes)
	agentID := "ag_" + randomHex(12)

	caps := req.Capabilities
	if caps == nil {
		caps = map[string]any{}
	}
	capsJSON, _ := json.Marshal(caps)
	remoteIP := clientIPFromRequest(r)

	if role == "remnawave" && connID.Valid && connID.String != "" {
		// Replace any previous agent bound to this Remnawave connection.
		if _, err = tx.ExecContext(ctx, `DELETE FROM agents WHERE role='remnawave' AND remnawave_connection_id=$1`, connID.String); err != nil {
			storageFailure(w)
			return
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO agents (
				id, node_id, auth_token_hash, auth_token_prefix, hostname, agent_version,
				os_family, os_distro, os_version, kernel_version, arch, capabilities_json,
				status, last_heartbeat_at, last_remote_addr, enrolled_at, created_at, updated_at,
				role, remnawave_connection_id
			) VALUES (
				$1, NULL, $2, $3, $4, $5,
				$6, $7, $8, $9, $10, $11::jsonb,
				'online', now(), $12, now(), now(), now(),
				'remnawave', $13
			)`,
			agentID, authHash, authPrefix, req.Hostname, req.AgentVersion,
			req.OSFamily, req.OSDistro, req.OSVersion, req.KernelVersion, req.Arch, string(capsJSON),
			remoteIP, connID.String,
		)
	} else {
		// Upsert node agent (agents_node_id_key is unique on node_id).
		err = tx.QueryRowContext(ctx, `
			INSERT INTO agents (
				id, node_id, auth_token_hash, auth_token_prefix, hostname, agent_version,
				os_family, os_distro, os_version, kernel_version, arch, capabilities_json,
				status, last_heartbeat_at, last_remote_addr, enrolled_at, created_at, updated_at,
				role, remnawave_connection_id
			) VALUES (
				$1, $2, $3, $4, $5, $6,
				$7, $8, $9, $10, $11, $12::jsonb,
				'online', now(), $13, now(), now(), now(),
				'node', NULL
			)
			ON CONFLICT (node_id) DO UPDATE SET
				auth_token_hash = EXCLUDED.auth_token_hash,
				auth_token_prefix = EXCLUDED.auth_token_prefix,
				hostname = EXCLUDED.hostname,
				agent_version = EXCLUDED.agent_version,
				os_family = EXCLUDED.os_family,
				os_distro = EXCLUDED.os_distro,
				os_version = EXCLUDED.os_version,
				kernel_version = EXCLUDED.kernel_version,
				arch = EXCLUDED.arch,
				capabilities_json = EXCLUDED.capabilities_json,
				status = 'online',
				last_heartbeat_at = now(),
				last_metrics_at = NULL,
				last_remote_addr = EXCLUDED.last_remote_addr,
				enrolled_at = now(),
				updated_at = now()
            WHERE NOT $14::boolean
			RETURNING id`,
			agentID, nodeID.String, authHash, authPrefix, req.Hostname, req.AgentVersion,
			req.OSFamily, req.OSDistro, req.OSVersion, req.KernelVersion, req.Arch, string(capsJSON),
			remoteIP, batch,
		).Scan(&agentID)
		if batch && errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, 409, map[string]string{"error": "node already paired"})
			return
		}
		if batch && err == nil {
			_, err = tx.ExecContext(ctx, "UPDATE nodes SET agent_status='online',management_mode='axottle_managed',status=CASE WHEN status IN ('planned','imported') THEN 'active' ELSE status END,updated_at=now() WHERE id=$1", nodeID.String)
		}
	}
	if err != nil {
		log.Printf("native-agent enroll upsert error: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to persist agent"})
		return
	}

	tokenResult, err := tx.ExecContext(ctx, `
		UPDATE agent_enrollment_tokens
		SET used_at = now(), used_by_agent = $1
		WHERE id = $2 AND (coalesce(token_kind,'single') <> 'single' OR used_at IS NULL)`, agentID, tokenID)
	if err != nil {
		storageFailure(w)
		return
	}
	if n, e := tokenResult.RowsAffected(); e != nil || n != 1 {
		writeJSON(w, 409, map[string]string{"error": "enrollment already used"})
		return
	}

	if nodeID.Valid && nodeID.String != "" {
		if _, err = tx.ExecContext(ctx, `
			INSERT INTO node_current_status (node_id, health_status, agent_status, last_heartbeat_at, updated_at)
			VALUES ($1, 'ok', 'online', now(), now())
			ON CONFLICT (node_id) DO UPDATE SET
				agent_status = 'online',
				health_status = 'ok',
				services_json = '{}',
				cpu_percent = DEFAULT, mem_percent = DEFAULT, disk_percent = DEFAULT,
				load_avg_1 = DEFAULT, uptime_seconds = DEFAULT,
				last_heartbeat_at = now(),
				updated_at = now()`, nodeID.String); err != nil {
			storageFailure(w)
			return
		}
	}

	// SSH setup promotes "managed" to "axottle_managed" after the first
	// heartbeat. Register the signed update channel before the first poll.
	if role == "node" && p.RegisterNative != nil {
		var project string
		err = tx.QueryRowContext(ctx, `SELECT project_id FROM nodes WHERE id=$1 AND status='active'
			AND management_mode IN ('managed','axottle_managed') AND coalesce(project_id,'')<>''`, nodeID.String).Scan(&project)
		// During attach the import stays unmanaged until its first heartbeat.
		// Only the wizard's own single-use invitation can opt it in.
		if errors.Is(err, sql.ErrNoRows) && tokenKind == "single" {
			err = tx.QueryRowContext(ctx, `SELECT n.project_id FROM nodes n
 JOIN node_install_recipes r ON r.node_id=n.id
 JOIN agent_enrollment_tokens t ON t.id=r.id AND t.node_id=n.id AND t.project_id=n.project_id
 WHERE n.id=$1 AND r.id=$2 AND n.status='imported' AND n.management_mode='unmanaged'
 AND n.project_id<>'' AND r.mode='native_ssh' AND r.status='running'
 AND r.params->>'remnawave_attach_mode'='attach_existing'`, nodeID.String, tokenID).Scan(&project)
		}
		if err == nil {
			err = p.RegisterNative(project, nodeID.String, agentID, authPrefix, req.AgentVersion)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "cannot initialize agent update policy"})
			return
		}
	}
	if err := tx.Commit(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to commit enrollment"})
		return
	}

	// Invalidate auth cache in case this node was re-enrolled with a new credential.
	p.mu.Lock()
	clear(p.authCache)
	p.mu.Unlock()

	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{
		"agent_id":                 agentID,
		"node_id":                  nodeID.String,
		"role":                     role,
		"remnawave_connection_id":  connID.String,
		"auth_token":               rawAuthToken,
		"heartbeat_period_seconds": 30,
		"metrics_period_seconds":   20,
	})
}

func (p *AgentPlane) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	ident, ok := p.authenticate(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var payload map[string]any
	if err := decodeJSONLimit(r, &payload, 64<<10); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid heartbeat body"})
		return
	}

	agentVersion := strField(payload, "agent_version")
	if agentVersion == "" {
		agentVersion = strField(payload, "version")
	}
	hostname := strField(payload, "hostname")
	arch := strField(payload, "arch")
	osFamily := strField(payload, "os_family")
	osDistro := strField(payload, "os_distro")
	osVersion := strField(payload, "os_version")
	kernelVersion := strField(payload, "kernel_version")
	healthHint := strField(payload, "health_hint")
	remoteIP := clientIPFromRequest(r)

	// Extract capability booleans (either nested in "capabilities" or top-level "can_*").
	caps := map[string]any{}
	if nested, ok := payload["capabilities"].(map[string]any); ok {
		for k, v := range nested {
			caps[k] = v
		}
	}
	for k, v := range payload {
		if _, ok := v.(bool); ok && (strings.HasPrefix(k, "can_") || strings.HasPrefix(k, "has_") || strings.HasPrefix(k, "decoy_")) {
			caps[k] = v
		}
	}
	capsJSON := ""
	if len(caps) > 0 {
		if b, err := json.Marshal(caps); err == nil {
			capsJSON = string(b)
		}
	}

	ctx := r.Context()
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	if !lockAgentReport(w, ctx, tx, ident.NodeID, false) {
		return
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE agents
		SET status = 'online',
		    last_heartbeat_at = now(),
		    last_remote_addr = CASE WHEN $2 <> '' THEN $2 ELSE last_remote_addr END,
		    agent_version = CASE WHEN $3 <> '' THEN $3 ELSE agent_version END,
		    hostname = CASE WHEN $4 <> '' THEN $4 ELSE hostname END,
		    arch = CASE WHEN $5 <> '' THEN $5 ELSE arch END,
		    os_family = CASE WHEN $6 <> '' THEN $6 ELSE os_family END,
		    os_distro = CASE WHEN $7 <> '' THEN $7 ELSE os_distro END,
		    os_version = CASE WHEN $8 <> '' THEN $8 ELSE os_version END,
		    kernel_version = CASE WHEN $9 <> '' THEN $9 ELSE kernel_version END,
		    capabilities_json = CASE WHEN $10 <> '' THEN $10::jsonb ELSE capabilities_json END,
		    updated_at = now()
		WHERE id = $1 AND auth_token_hash = $11`,
		ident.ID, remoteIP, agentVersion, hostname, arch, osFamily, osDistro, osVersion, kernelVersion, capsJSON, ident.credentialHash,
	)
	if err != nil {
		log.Printf("native-agent heartbeat update failed agent=%s: %v", ident.ID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "heartbeat update failed"})
		return
	}

	if !acceptedAgentReport(w, res) {
		return
	}
	if ident.NodeID != "" {
		if _, err = tx.ExecContext(ctx, `
			INSERT INTO node_current_status (node_id, health_status, agent_status, last_heartbeat_at, updated_at)
			VALUES ($1, coalesce(nullif($2,''),'ok'), 'online', now(), now())
			ON CONFLICT (node_id) DO UPDATE SET
				agent_status = 'online',
				health_status = CASE WHEN $2 <> '' THEN $2 ELSE node_current_status.health_status END,
				last_heartbeat_at = now(),
				updated_at = now()`,
			ident.NodeID, healthHint,
		); err != nil {
			storageFailure(w)
			return
		}
	}
	if err = tx.Commit(); err != nil {
		storageFailure(w)
		return
	}

	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"server_time": time.Now().UTC().Format(time.RFC3339),
	})
}

// A negative result skips BEGIN / row locks / ROLLBACK for an idle node.
// A positive result is only a hint. leaseNextTask still validates the
// registration, installation replay and permissions inside the transaction.
func (p *AgentPlane) pollReady(ctx context.Context, ident AgentIdentity, first bool) (bool, error) {
	if ident.NodeID == "" {
		return true, nil
	}
	// Record contact once per request, including a 204. PostgreSQL executes
	// this modifying CTE even when the queue is empty.
	const contact = `UPDATE nodes SET last_seen_at=clock_timestamp()
		WHERE id=$1 AND status<>'removed' AND management_mode<>'agentless'
		AND (last_seen_at IS NULL OR last_seen_at < statement_timestamp()-interval '30 seconds')
		AND EXISTS (SELECT FROM agents WHERE id=$2 AND node_id=$1 AND auth_token_hash=$3)`
	if ident.Role != "node" {
		// Connection agents can lease work for nodes other than their own.
		if first {
			_, err := p.db.ExecContext(ctx, contact, ident.NodeID, ident.ID, ident.credentialHash)
			return true, err
		}
		return true, nil
	}
	// Include install leases in the replay window before checking their poll binding.
	// No payload or task ID is read on this path.
	const work = `SELECT EXISTS (SELECT FROM agent_tasks
		WHERE node_id=$1 AND status IN ('pending','leased')
		AND (kind<>'subscription.gateway.check' OR created_at<=now()-interval '5 seconds')
		AND (status='pending' OR (lease_expires_at<now() AND kind NOT IN ('remnanode.install','subscription.check','subscription.install','subscription.gateway.install','subscription.gateway.check'))
			OR (kind='remnanode.install' AND agent_id=$2 AND created_by='axottle-install'
				AND lease_expires_at>now()+interval '45 minutes' AND created_at>now()-interval '1 minute')))`
	var ready bool
	var err error
	if first {
		err = p.db.QueryRowContext(ctx, "WITH seen AS ("+contact+") "+work, ident.NodeID, ident.ID, ident.credentialHash).Scan(&ready)
	} else {
		err = p.db.QueryRowContext(ctx, work, ident.NodeID, ident.ID).Scan(&ready)
	}
	return ready, err
}

func (p *AgentPlane) handleTaskPoll(w http.ResponseWriter, r *http.Request) {
	ident, ok := p.authenticate(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	params := r.URL.Query()
	pollID := params.Get("poll_id")
	if pollID != "" && (len(pollID) < 20 || len(pollID) > 64 || !agentIDPattern.MatchString(pollID)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid poll id"})
		return
	}
	waitSec := 25
	if raw := strings.TrimSpace(params.Get("wait")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			waitSec = max(0, min(25, n))
		}
	}

	targetKey := ident.NodeID
	if ident.Role == "remnawave" && ident.RemnawaveConnectionID != "" {
		targetKey = ident.RemnawaveConnectionID
	}

	// Subscribe before reading the queue so a producer committing during the
	// contact update cannot lose its wakeup. Keep the subscription across
	// periodic reads and replace it only when NotifyTarget closes the channel.
	var ch chan struct{}
	var unsubscribe func()
	if waitSec > 0 {
		ch, unsubscribe = p.subscribeTarget(targetKey)
		defer func() { unsubscribe() }()
	}
	deadline := time.Now().Add(time.Duration(waitSec) * time.Second)
	for first := true; ; first = false {
		ready, err := p.pollReady(r.Context(), ident, first)
		if err != nil && first {
			if r.Context().Err() == nil {
				storageFailure(w)
			}
			return
		}
		var task *leasedTaskEnvelope
		if err == nil && ready {
			task, err = p.leaseNextTask(r.Context(), ident, pollID)
		}
		if err != nil {
			if r.Context().Err() != nil {
				return
			}
			log.Printf("native-agent poll error agent=%s: %v", ident.ID, err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "task poll failed"})
			return
		}
		if task != nil {
			if subscriptionTask(task.Kind) {
				w.Header().Set("Cache-Control", "private, no-store")
			}
			w.Header().Set("X-Axottle-Engine", "native-go")
			writeJSON(w, http.StatusOK, task)
			return
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			w.Header().Set("X-Axottle-Engine", "native-go")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		step := min(rem, 1500*time.Millisecond)
		timer := time.NewTimer(step)
		select {
		case <-r.Context().Done():
			timer.Stop()
			return
		case <-ch:
			timer.Stop()
			ch, unsubscribe = p.subscribeTarget(targetKey)
		case <-timer.C:
		}
	}
}

type leasedTaskEnvelope struct {
	ResumeInstall bool            `json:"resume_install,omitempty"`
	ID            string          `json:"id"`
	Kind          string          `json:"kind"`
	Payload       json.RawMessage `json:"payload"`
}

var errTaskSize = errors.New("task exceeds agent envelope limit")

func validateTaskSize(id, kind string, payload json.RawMessage) error {
	wire, err := json.Marshal(leasedTaskEnvelope{ID: id, Kind: kind, Payload: payload})
	if err != nil {
		return err
	}
	if len(wire)+1 > agenttasks.EnvelopeLimit(kind) {
		return errTaskSize
	}
	return nil
}

func botHostTask(kind string) bool {
	switch kind {
	case "capabilities.recheck", "metrics.collect_now", "netaddr.inventory", "security.check", "security_services.detect", "security_services.install", "ufw.status", "ufw.preview", "ufw.apply_rule", "ufw.management.inspect", "ufw.management.apply", "crowdsec.status", "scanner_guard.status", "smtp_policy.apply", "egress_guard.status", "egress_guard.apply", "conntrack.snapshot", "abuse.log_excerpt", "security.apply", "logs.tail", "service.status", "systemd.inspect", "systemd.journal", "performance.check":
		return true
	}
	return false
}

// Dedicated delivery nodes retain host monitoring, maintenance and the
// subscription role. A stale VPN task must not replace their HTTPS listener.
func nodeTaskConflict(nodeType, kind string) string {
	switch nodeType {
	case "bot_runner":
		if !botHostTask(kind) {
			return "Для ноды «Только боты» эта задача недоступна."
		}
	case "subscription":
		family, _, _ := strings.Cut(kind, ".")
		switch family {
		case "remnanode", "relay", "warp", "haproxy", "decoy", "webserver":
			return "Для сервера подписок эта задача недоступна."
		}
	}
	return ""
}

func (p *AgentPlane) leaseNextTask(ctx context.Context, ident AgentIdentity, pollID string) (*leasedTaskEnvelope, error) {
	// Only replay a lost response to the same poll of the enrolled agent.
	// The secret and the poll binding expire with the live setup job.
	var replay string
	if pollID != "" && ident.Role == "node" {
		p.installKeys.Range(func(id, value any) bool {
			k := value.(installKey)
			if k.pollID == pollID && k.agent == ident.ID && k.node == ident.NodeID {
				replay = id.(string)
				return false
			}
			return true
		})
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var query string
	var args []any
	if ident.Role == "remnawave" && ident.RemnawaveConnectionID != "" {
		query = `
			SELECT id, kind, payload_json::text, coalesce(node_id,'')
			FROM agent_tasks
			WHERE remnawave_connection_id = $1
			  AND NOT EXISTS (SELECT FROM nodes n WHERE n.id=agent_tasks.node_id
			                       AND (n.status='removed' OR n.management_mode='agentless'))
			  AND (status = 'pending' OR (status = 'leased' AND lease_expires_at < now() AND kind NOT IN ('remnanode.install','subscription.check','subscription.install','subscription.gateway.install','subscription.gateway.check')))
			ORDER BY created_at ASC
			LIMIT 1
			FOR UPDATE SKIP LOCKED`
		args = []any{ident.RemnawaveConnectionID}
	} else {
		query = `
			SELECT id, kind, payload_json::text, coalesce(node_id,'')
			FROM agent_tasks
			WHERE node_id = $1
              AND (kind<>'subscription.gateway.check' OR created_at<=now()-interval '5 seconds')
			  AND (status = 'pending' OR (status = 'leased' AND lease_expires_at < now() AND kind NOT IN ('remnanode.install','subscription.check','subscription.install','subscription.gateway.install','subscription.gateway.check'))
			       OR (id=$2 AND kind='remnanode.install' AND created_by='axottle-install' AND agent_id=$3
			           AND status='leased' AND lease_expires_at > now() + interval '45 minutes' AND created_at > now() - interval '1 minute'))
			ORDER BY (id=$2) DESC, created_at ASC
			LIMIT 1
			FOR UPDATE SKIP LOCKED`
		args = []any{ident.NodeID, replay, ident.ID}
	}

	var id, kind, payloadRaw, taskNode string
	err = tx.QueryRowContext(ctx, query, args...).Scan(&id, &kind, &payloadRaw, &taskNode)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	// An in-flight long poll can outlive a new enrollment on another Core.
	if ident.credentialHash != "" {
		var current string
		err := tx.QueryRowContext(ctx, `SELECT id FROM agents WHERE id=$1 AND auth_token_hash=$2 FOR SHARE SKIP LOCKED`, ident.ID, ident.credentialHash).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
	}

	// Bot polling runs on a separate lease. Recheck dedicated node roles
	// here as well, even for requests made by a legacy client.
	if taskNode != "" {
		// Check only after finding work. An idle long poll should not lock a
		// node row. Removal and mode changes take the node first.
		var nodeType string
		err := tx.QueryRowContext(ctx, `SELECT node_type FROM nodes
			WHERE id=$1 AND status<>'removed' AND management_mode<>'agentless'
			FOR SHARE SKIP LOCKED`, taskNode).Scan(&nodeType)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if reason := nodeTaskConflict(nodeType, kind); reason != "" && ident.Role != "remnawave" {
			if _, err := tx.ExecContext(ctx, `UPDATE agent_tasks SET status='failed',agent_id=$2,finished_at=now(),updated_at=now(),lease_expires_at=NULL,error_message=$3 WHERE id=$1`, id, ident.ID, reason); err != nil {
				return nil, err
			}
			if err := tx.Commit(); err != nil {
				return nil, err
			}
			p.notifyTaskDone(id)
			return nil, nil
		}
	}
	if kind == repairKind {
		allowed, err := allowRepairLease(ctx, tx, ident, id)
		if err != nil {
			return nil, err
		}
		if !allowed {
			if _, err := tx.ExecContext(ctx, `UPDATE agent_tasks SET status='canceled',lease_expires_at=NULL,
				finished_at=clock_timestamp(),updated_at=clock_timestamp(),error_message='Условия восстановления изменились или срок задания истёк.' WHERE id=$1`, id); err != nil {
				return nil, err
			}
			return nil, tx.Commit()
		}
	}
	if subscriptionTask(kind) {
		wire, err := rolePayload(ctx, tx, ident, id, kind, p.Secrets)
		if err != nil {
			return nil, err
		}
		if wire == nil {
			if _, err := tx.ExecContext(ctx, `UPDATE agent_tasks SET status='canceled',lease_expires_at=NULL,
    finished_at=clock_timestamp(),updated_at=clock_timestamp(),error_message='Назначение сервера выдачи изменилось или истёк срок задания.' WHERE id=$1`, id); err != nil {
				return nil, err
			}
			if err := tx.Commit(); err != nil {
				return nil, err
			}
			p.notifyTaskDone(id)
			return nil, nil
		}
		payloadRaw = string(wire)
	}
	var resume bool
	if kind == "remnanode.install" {
		if key, ok := p.installKeys.Load(id); ok {
			k := key.(installKey)
			if ident.ID != k.agent || ident.NodeID != k.node {
				return nil, errors.New("installation registration changed")
			}
			// Only the enrolled agent receives the secret. Never store it in
			// task history, in the recipe or in the panel's HTTP responses.
			wire, err := json.Marshal(map[string]any{"secret_key": k.secret, "node_port": k.port, "axottle_expected_agent_id": k.agent})
			if err != nil {
				return nil, err
			}
			payloadRaw = string(wire)
			resume = k.resume
			if id == replay {
				// Don't extend the deadline or enqueue another operation.
				return &leasedTaskEnvelope{ID: id, Kind: kind, Payload: wire, ResumeInstall: resume}, nil
			}
			k.pollID = pollID
			if !p.installKeys.CompareAndSwap(id, key, k) {
				return nil, errors.New("installation no longer active")
			}
		} else if id == replay {
			return nil, nil
		}
	}
	// Older panels and external producers may have queued oversized tasks.
	// End the task once instead of leasing it again every five minutes.
	if sizeErr := validateTaskSize(id, kind, json.RawMessage(payloadRaw)); sizeErr != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE agent_tasks SET status='failed',agent_id=$2,
          error_message=$3, finished_at=now(), updated_at=now(),lease_expires_at=NULL WHERE id=$1`, id, ident.ID, sizeErr.Error()); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		p.notifyTaskDone(id)
		return nil, nil
	}
	// A lost poll response leaves a committed lease. Only short read-only
	// monitoring jobs can safely retry before the next one-minute sample.
	_, err = tx.ExecContext(ctx, `
		UPDATE agent_tasks
		SET status = 'leased',
		    agent_id = $2,
		    leased_at = now(),
		    lease_expires_at = now() + CASE
		        WHEN created_by='axottle-delivery' AND kind IN ('subscription.check','subscription.install','subscription.gateway.install','subscription.gateway.check') THEN interval '60 seconds'
		        WHEN created_by='axottle-install' AND kind='remnanode.install' THEN interval '46 minutes'
		        WHEN created_by='axottle-install' AND kind='ufw.bootstrap' THEN interval '10 minutes'
		        WHEN created_by='axottle-availability' AND kind='availability.check' THEN interval '35 seconds'
                WHEN created_by = 'axottle-abuse' AND kind = 'conntrack.snapshot' THEN interval '30 seconds'
		        WHEN created_by = 'axottle-watch' AND kind IN ('listener.inspect','warp.status') THEN interval '30 seconds'
		        ELSE interval '5 minutes'
		    END,
		    started_at = COALESCE(started_at, now()),
		    updated_at = now()
		WHERE id = $1`, id, ident.ID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(payloadRaw) == "" {
		payloadRaw = "{}"
	}
	return &leasedTaskEnvelope{
		ID:            id,
		Kind:          kind,
		Payload:       json.RawMessage(payloadRaw),
		ResumeInstall: resume,
	}, nil
}

func (p *AgentPlane) handleTaskResult(w http.ResponseWriter, r *http.Request, taskID string) {
	ident, authStatus := p.authenticateStatus(r)
	if authStatus == http.StatusGone {
		writeJSON(w, http.StatusGone, map[string]string{"error": "node no longer accepts task results"})
		return
	}
	if authStatus != http.StatusOK {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if !agentIDPattern.MatchString(taskID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid task id"})
		return
	}

	var body struct {
		Status       string          `json:"status"`
		StartedAt    *time.Time      `json:"started_at"`
		FinishedAt   *time.Time      `json:"finished_at"`
		Result       json.RawMessage `json:"result"`
		ErrorMessage string          `json:"error_message"`
		ErrorAlt     string          `json:"error"`
	}
	if err := decodeJSONLimit(r, &body, 4<<20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid task result body"})
		return
	}
	status := strings.ToLower(strings.TrimSpace(body.Status))
	if status != "succeeded" && status != "failed" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "status must be succeeded or failed"})
		return
	}
	errMsg := body.ErrorMessage
	if errMsg == "" {
		errMsg = body.ErrorAlt
	}
	resJSON := "{}"
	if len(body.Result) > 0 && json.Valid(body.Result) {
		resJSON = string(body.Result)
	}

	ctx := r.Context()
	var currentStatus, kind string
	var taskNodeID, taskConnID sql.NullString
	err := p.db.QueryRowContext(ctx, `
		SELECT status, kind, node_id, remnawave_connection_id
		FROM agent_tasks WHERE id = $1`, taskID,
	).Scan(&currentStatus, &kind, &taskNodeID, &taskConnID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusGone, map[string]string{"error": "task no longer exists"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "task lookup failed"})
		return
	}
	// Enforce ownership: agent may only finish tasks belonging to its own node/connection.
	if ident.Role == "remnawave" {
		if !taskConnID.Valid || taskConnID.String != ident.RemnawaveConnectionID {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "task belongs to another connection"})
			return
		}
	} else {
		if !taskNodeID.Valid || taskNodeID.String != ident.NodeID {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "task belongs to another node"})
			return
		}
	}
	if currentStatus == "succeeded" || currentStatus == "failed" || currentStatus == "canceled" {
		writeJSON(w, http.StatusGone, map[string]string{"error": "task already finished"})
		return
	}

	finishedAt := time.Now().UTC()
	if body.FinishedAt != nil && !body.FinishedAt.IsZero() {
		finishedAt = body.FinishedAt.UTC()
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "task storage unavailable"})
		return
	}
	defer tx.Rollback()
	if !lockAgentReport(w, ctx, tx, taskNodeID.String, taskNodeID.String == ident.NodeID) {
		return
	}
	if subscriptionTask(kind) {
		var valid bool
		status, resJSON, valid, err = roleResult(ctx, tx, ident, taskID, kind, status, body.Result, p.Secrets)
		if err != nil {
			storageFailure(w)
			return
		}
		if !valid {
			writeJSON(w, http.StatusGone, map[string]string{"error": "delivery task is no longer active"})
			return
		}
		finishedAt = time.Now().UTC()
		errMsg = ""
		if status == "failed" {
			errMsg = "Агент не подтвердил состояние сервера выдачи."
		}
	}
	updated, err := tx.ExecContext(ctx, `
  UPDATE agent_tasks
  SET status = $2,
		    agent_id = $3,
		    result_json = $4::jsonb,
		    error_message = $5,
		    finished_at = $6,
		    updated_at = now()
		WHERE id = $1 AND status NOT IN ('succeeded','failed','canceled')
		  AND NOT EXISTS (SELECT FROM nodes n WHERE n.id=agent_tasks.node_id AND n.status='removed')`,
		taskID, status, ident.ID, resJSON, errMsg, finishedAt,
	)
	if err != nil {
		log.Printf("native-agent task result update failed id=%s: %v", taskID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save task result"})
		return
	}
	if n, _ := updated.RowsAffected(); n == 0 {
		writeJSON(w, http.StatusGone, map[string]string{"error": "task no longer pending"})
		return
	}

	if status == "succeeded" && kind == "webserver.config" && ident.NodeID != "" {
		status, err = finishDomainSwitch(ctx, tx, ident.NodeID, taskID, ident.ID, resJSON)
		if err != nil {
			log.Printf("native-agent domain result update failed id=%s: %v", taskID, err)
			writeJSON(w, 503, map[string]string{"error": "domain result write failed"})
			return
		}
		if status == "succeeded" {
			if err = queueSiteRenewal(ctx, tx, ident.NodeID, taskID, ident.ID, []byte(resJSON)); err != nil {
				writeJSON(w, 503, map[string]string{"error": "renewal task write failed"})
				return
			}
		}
	}
	if kind == "decoy.install" && ident.NodeID != "" {
		if err := finishSite(ctx, tx, ident.NodeID, taskID, status, resJSON); err != nil {
			log.Printf("native-agent site result update failed id=%s: %v", taskID, err)
			writeJSON(w, 503, map[string]string{"error": "site result write failed"})
			return
		}
	}
	if kind == "decoy.remove" && ident.NodeID != "" {
		status, err = finishSiteRemoval(ctx, tx, ident.NodeID, taskID, status, resJSON, errMsg)
		if err != nil {
			log.Printf("native-agent removal result update failed id=%s: %v", taskID, err)
			writeJSON(w, 503, map[string]string{"error": "site result write failed"})
			return
		}
	}
	if status == "succeeded" && kind == "netaddr.inventory" && ident.NodeID != "" {
		if err := syncNodeIPInventory(ctx, tx, ident.NodeID, resJSON, finishedAt); err != nil {
			var rejected inventoryRejection
			if !errors.As(err, &rejected) {
				writeJSON(w, 503, map[string]string{"error": "network inventory write failed"})
				return
			}
			// Acknowledge delivery, but don't report a discarded snapshot as a
			// successful refresh to the panel or consumers of the task history.
			status = "failed"
			if _, err := tx.ExecContext(ctx, `UPDATE agent_tasks SET status='failed',error_message=$2 WHERE id=$1`, taskID, rejected.Error()); err != nil {
				writeJSON(w, 503, map[string]string{"error": "task storage unavailable"})
				return
			}
		}
	}
	if err := tx.Commit(); err != nil {
		writeJSON(w, 503, map[string]string{"error": "task commit failed"})
		return
	}
	p.notifyTaskDone(taskID)
	if p.onTaskCompleted != nil {
		go func(id, k, st string) {
			hCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			p.onTaskCompleted(hCtx, id, k, st)
		}(taskID, kind, status)
	}

	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type inventoryRejection string

func (e inventoryRejection) Error() string { return string(e) }

func syncNodeIPInventory(ctx context.Context, tx *sql.Tx, nodeID, raw string, finished time.Time) error {
	var report struct {
		Status, Reason string
		Checked        time.Time `json:"checked_at"`
		Partial        bool
		Addresses      []struct {
			IP, Iface, Interface string
			IsPrimary            *bool `json:"is_primary"`
			PrefixLen            *int  `json:"prefix_len"`
		}
		Interfaces, Routes, Rules json.RawMessage
	}
	if json.Unmarshal([]byte(raw), &report) != nil {
		return inventoryRejection("invalid network inventory")
	}
	if report.Status != "" && report.Status != "ok" && report.Status != "partial" {
		return inventoryRejection("network inventory " + report.Status + ": " + report.Reason)
	}
	if report.Addresses == nil {
		return inventoryRejection("missing network addresses")
	}
	if report.Checked.IsZero() {
		report.Checked = finished
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,87))`, nodeID); err != nil {
		return err
	}
	var last sql.NullTime
	if err := tx.QueryRowContext(ctx, `SELECT max(checked_at) FROM node_network_state WHERE node_id=$1`, nodeID).Scan(&last); err != nil {
		return err
	}
	if last.Valid && !report.Checked.Truncate(time.Microsecond).After(last.Time) {
		return inventoryRejection("network inventory superseded by an equal or newer snapshot")
	}
	arr := func(v json.RawMessage) any {
		if len(v) > 0 && v[0] == '[' {
			return string(v)
		}
		return nil
	}
	ifaces, routes, rules := arr(report.Interfaces), arr(report.Routes), arr(report.Rules)
	full := report.Status == "ok" && !report.Partial && ifaces != nil && routes != nil && rules != nil
	seen := []string{}
	for _, a := range report.Addresses {
		ip := net.ParseIP(strings.TrimSpace(a.IP))
		if ip == nil {
			full = false
			continue
		}
		family := "v6"
		bits := net.IPv6len * 8
		if ip.To4() != nil {
			family = "v4"
			bits = net.IPv4len * 8
		}
		if a.PrefixLen != nil && (*a.PrefixLen < 0 || *a.PrefixLen > bits) {
			full = false
			a.PrefixLen = nil
		}
		iface := a.Iface
		if iface == "" {
			iface = a.Interface
		}
		seen = append(seen, ip.String())
		if _, err := tx.ExecContext(ctx, `INSERT INTO node_ips(node_id,ip,family,iface,is_primary,present,last_seen_at,updated_at,prefix_len)
			VALUES($1,$2,$3,$4,coalesce($5::boolean,false),true,$6,now(),coalesce($7::integer,0))
			ON CONFLICT(node_id,ip) DO UPDATE SET family=excluded.family,iface=coalesce(nullif(excluded.iface,''),node_ips.iface),
				is_primary=coalesce($5::boolean,node_ips.is_primary),present=true,last_seen_at=$6,updated_at=now(),
				prefix_len=CASE WHEN node_ips.managed THEN node_ips.prefix_len ELSE coalesce($7::integer,node_ips.prefix_len) END`,
			nodeID, ip.String(), family, iface, a.IsPrimary, report.Checked, a.PrefixLen); err != nil {
			return err
		}
	}
	if full {
		if _, err := tx.ExecContext(ctx, `UPDATE node_ips SET present=false,updated_at=now() WHERE node_id=$1 AND present AND NOT(split_part(ip::text,'/',1)=ANY($2::text[]))`, nodeID, seen); err != nil {
			return err
		}
	}
	state := "partial"
	if full {
		state = "ok"
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO node_network_state(node_id,status,reason,interfaces_json,routes_json,rules_json,checked_at)
		VALUES($1,$2,$7,coalesce($3::jsonb,'[]'),coalesce($4::jsonb,'[]'),coalesce($5::jsonb,'[]'),$6)
		ON CONFLICT(node_id) DO UPDATE SET status=$2,reason=$7,interfaces_json=coalesce($3::jsonb,node_network_state.interfaces_json),routes_json=coalesce($4::jsonb,node_network_state.routes_json),rules_json=coalesce($5::jsonb,node_network_state.rules_json),checked_at=$6`, nodeID, state, ifaces, routes, rules, report.Checked, report.Reason)
	return err
}

// The node lock serializes registration with this write. A previous agent can
// finish uploading after a new enrollment reused its ID, so compare the same
// credential that authenticated the report as part of the update.
func acceptedAgentReport(w http.ResponseWriter, result sql.Result) bool {
	count, err := result.RowsAffected()
	if err != nil {
		storageFailure(w)
		return false
	}
	if count != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return false
	}
	return true
}

func (p *AgentPlane) handleMetrics(w http.ResponseWriter, r *http.Request) {
	ident, ok := p.authenticate(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if ident.NodeID == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var m struct {
		Timestamp      *time.Time `json:"timestamp"`
		CPUPercent     *float64   `json:"cpu_percent"`
		LoadAvg1       float64    `json:"load_avg_1"`
		LoadAvg5       float64    `json:"load_avg_5"`
		LoadAvg15      float64    `json:"load_avg_15"`
		MemTotalBytes  int64      `json:"mem_total_bytes"`
		MemUsedBytes   *int64     `json:"mem_used_bytes"`
		SwapTotalBytes int64      `json:"swap_total_bytes"`
		SwapUsedBytes  int64      `json:"swap_used_bytes"`
		DiskTotalBytes int64      `json:"disk_total_bytes"`
		DiskUsedBytes  *int64     `json:"disk_used_bytes"`
		NetRxBytes     int64      `json:"net_rx_bytes"`
		NetTxBytes     int64      `json:"net_tx_bytes"`
		NetRxBps       *float64   `json:"net_rx_bps"`
		NetTxBps       *float64   `json:"net_tx_bps"`
		UptimeSeconds  int64      `json:"uptime_seconds"`
	}
	if err := decodeJSONLimit(r, &m, 64<<10); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid metrics payload"})
		return
	}
	ts := time.Now().UTC()
	if m.Timestamp != nil && !m.Timestamp.IsZero() {
		ts = m.Timestamp.UTC()
	}

	// The historical numeric columns are NOT NULL. Preserve omitted readings
	// alongside the sample so a missing reading cannot look like an idle host.
	var cpu float64
	var memUsed, diskUsed int64
	if m.CPUPercent != nil {
		cpu = *m.CPUPercent
	}
	if m.MemUsedBytes != nil {
		memUsed = *m.MemUsedBytes
	}
	if m.DiskUsedBytes != nil {
		diskUsed = *m.DiskUsedBytes
	}
	ctx := r.Context()
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	if !lockAgentReport(w, ctx, tx, ident.NodeID, false) {
		return
	}
	res, err := tx.ExecContext(ctx, `UPDATE agents SET last_metrics_at = now(), updated_at = now()
		WHERE id = $1 AND auth_token_hash = $2`, ident.ID, ident.credentialHash)
	if err != nil {
		storageFailure(w)
		return
	}
	if !acceptedAgentReport(w, res) {
		return
	}
	_, err = tx.ExecContext(ctx, `
 INSERT INTO node_metrics (
			node_id, agent_id, ts, cpu_percent, load_avg_1, load_avg_5, load_avg_15,
			mem_total_bytes, mem_used_bytes, swap_total_bytes, swap_used_bytes,
			disk_total_bytes, disk_used_bytes, net_rx_bytes, net_tx_bytes,
			net_rx_bps, net_tx_bps, uptime_seconds, extra_json
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7,
			$8, $9, $10, $11,
			$12, $13, $14, $15,
			coalesce($16::float8,0), coalesce($17::float8,0), $18, jsonb_build_object('received_at',now(),'cpu_missing',$19::boolean,
			 'mem_missing',$20::boolean,'disk_missing',$21::boolean,'rx_missing',$16::float8 IS NULL,'tx_missing',$17::float8 IS NULL)
		)`,
		ident.NodeID, ident.ID, ts, cpu, m.LoadAvg1, m.LoadAvg5, m.LoadAvg15,
		m.MemTotalBytes, memUsed, m.SwapTotalBytes, m.SwapUsedBytes,
		m.DiskTotalBytes, diskUsed, m.NetRxBytes, m.NetTxBytes,
		m.NetRxBps, m.NetTxBps, m.UptimeSeconds, m.CPUPercent == nil, m.MemUsedBytes == nil, m.DiskUsedBytes == nil,
	)
	if err != nil {
		log.Printf("native-agent metrics insert failed node=%s: %v", ident.NodeID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to store metrics"})
		return
	}

	var memPct, diskPct float64
	if m.MemTotalBytes > 0 {
		memPct = 100.0 * float64(memUsed) / float64(m.MemTotalBytes)
	}
	if m.DiskTotalBytes > 0 {
		diskPct = 100.0 * float64(diskUsed) / float64(m.DiskTotalBytes)
	}
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO node_current_status (
			node_id, health_status, agent_status, cpu_percent, mem_percent, disk_percent,
			load_avg_1, uptime_seconds, updated_at
		) VALUES ($1, 'ok', 'online', $2, $3, $4, $5, $6, now())
		ON CONFLICT (node_id) DO UPDATE SET
			agent_status = 'online',
			cpu_percent = EXCLUDED.cpu_percent,
			mem_percent = EXCLUDED.mem_percent,
			disk_percent = EXCLUDED.disk_percent,
			load_avg_1 = EXCLUDED.load_avg_1,
			uptime_seconds = EXCLUDED.uptime_seconds,
			updated_at = now()`,
		ident.NodeID, cpu, memPct, diskPct, m.LoadAvg1, m.UptimeSeconds,
	); err != nil {
		storageFailure(w)
		return
	}
	if err = tx.Commit(); err != nil {
		storageFailure(w)
		return
	}

	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (p *AgentPlane) handleServices(w http.ResponseWriter, r *http.Request) {
	ident, ok := p.authenticate(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if ident.NodeID == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var body struct {
		Timestamp *time.Time `json:"timestamp"`
		Services  []struct {
			Name     string `json:"name"`
			State    string `json:"state"`
			SubState string `json:"sub_state"`
			Detail   string `json:"detail"`
		} `json:"services"`
	}
	if err := decodeJSONLimit(r, &body, 256<<10); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid services payload"})
		return
	}

	ts := time.Now().UTC()
	if body.Timestamp != nil && !body.Timestamp.IsZero() {
		ts = body.Timestamp.UTC()
	}
	ctx := r.Context()
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "service summary unavailable"})
		return
	}
	defer tx.Rollback()
	if !lockAgentReport(w, ctx, tx, ident.NodeID, true) {
		return
	}
	// Service reports do not update agents. Recheck once under the same
	// node lock before writing the service snapshot or its events.
	var current bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM agents WHERE id=$1 AND node_id=$2 AND auth_token_hash=$3)`,
		ident.ID, ident.NodeID, ident.credentialHash).Scan(&current); err != nil {
		storageFailure(w)
		return
	}
	if !current {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	summary := map[string]string{}
	for _, svc := range body.Services {
		name := strings.TrimSpace(svc.Name)
		if name == "" || len(name) > 128 {
			continue
		}
		state := strings.TrimSpace(svc.State)
		if state == "" {
			state = "unknown"
		}
		// Service snapshots are overwritten. Retain the time of actual
		// transitions for the chart, without emitting periodic duplicates.
		var prior string
		if name == "docker:remnanode" || name == "remnanode.service" {
			err = tx.QueryRowContext(ctx, `SELECT s.state FROM node_services s
              JOIN agents a ON a.id=s.agent_id AND a.node_id=s.node_id
              WHERE s.node_id=$1 AND s.name=$2 AND s.agent_id=$3 AND s.ts>=a.enrolled_at
              AND s.ts<$4 AND $4<=now()+interval '1 minute' FOR UPDATE OF s`, ident.NodeID, name, ident.ID, ts).Scan(&prior)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				storageFailure(w)
				return
			}
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO node_services (node_id, agent_id, name, state, sub_state, detail, ts)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (node_id, name) DO UPDATE SET
				agent_id = EXCLUDED.agent_id,
				state = EXCLUDED.state,
				sub_state = EXCLUDED.sub_state,
				detail = EXCLUDED.detail,
				ts = EXCLUDED.ts
            WHERE node_services.ts < EXCLUDED.ts OR node_services.ts>now()+interval '1 minute'
              OR node_services.agent_id IS DISTINCT FROM EXCLUDED.agent_id`,
			ident.NodeID, ident.ID, name, state, svc.SubState, svc.Detail, ts,
		)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": "service summary write failed"})
			return
		}
		count, err := res.RowsAffected()
		if err != nil {
			storageFailure(w)
			return
		}
		if count == 0 {
			continue
		}
		summary[name] = state
		if prior != "" && prior != "unknown" && prior != state && (prior == "active" || state == "active") {
			var severity, message string
			switch state {
			case "active":
				severity, message = "info", "Remnanode запущен"
			case "failed", "inactive", "stopped", "exited", "dead", "absent":
				severity, message = "error", "Remnanode остановлен"
			default:
				continue
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO node_events(node_id,agent_id,kind,severity,message,created_at,details_json)
              VALUES ($1,$2,'remnanode.state',$3,$4,$5,jsonb_build_object('service',$6::text,'from',$7::text,'to',$8::text))`,
				ident.NodeID, ident.ID, severity, message, ts, name, prior, state)
			if err != nil {
				storageFailure(w)
				return
			}
		}
	}
	if len(summary) > 0 {
		if b, err := json.Marshal(summary); err == nil {
			_, err = tx.ExecContext(ctx, `
				INSERT INTO node_current_status (node_id, services_json, updated_at)
				VALUES ($1, $2::jsonb, now())
				ON CONFLICT (node_id) DO UPDATE SET
					services_json = coalesce(node_current_status.services_json,'{}'::jsonb) || EXCLUDED.services_json,
					updated_at = now()`,
				ident.NodeID, string(b),
			)
			if err != nil {
				writeJSON(w, 500, map[string]string{"error": "service state write failed"})
				return
			}
		}
	}

	if err := tx.Commit(); err != nil {
		writeJSON(w, 500, map[string]string{"error": "service summary commit failed"})
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func decodeJSONLimit(r *http.Request, out any, limit int64) error {
	if r.Body == nil {
		return errors.New("empty body")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > limit {
		return fmt.Errorf("request body exceeds %d bytes", limit)
	}
	return json.Unmarshal(raw, out)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func strField(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return strings.TrimSpace(v)
}

func clientIPFromRequest(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		if ip := strings.TrimSpace(first); ip != "" {
			return ip
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// Do not fall back to a shorter retention period when policy storage fails.
func pruneMetrics(ctx context.Context, db *sql.DB) error {
	p, _, err := healthstore.Load(ctx, db)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `DELETE FROM node_metrics WHERE ts < now()-make_interval(days=>$1)`, p.Days)
	return err
}
