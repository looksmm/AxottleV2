package coreapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/looksmm/AxottleV2/internal/auth"
)

type workspace struct {
	dsn, dir, key, origin string
	mu                    sync.Mutex
	challenges            map[string]telegramChallenge
}

func newWorkspace(cfg Config) *workspace {
	ws := &workspace{dsn: cfg.DatabaseURL, dir: cfg.DataDir, key: cfg.SecretKey, challenges: make(map[string]telegramChallenge)}
	u, err := url.Parse(strings.TrimSpace(cfg.PublicURL))
	if err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == "" {
		ws.origin = "https://" + u.Host
	}
	return ws
}
func opaque(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func digestToken(v string) string { sum := sha256.Sum256([]byte(v)); return hex.EncodeToString(sum[:]) }

type confirmation struct {
	Password string `json:"password"`
	TOTP     string `json:"totp_code"`
}

func (s *Server) confirmWorkspace(w http.ResponseWriter, r *http.Request, c confirmation) bool {
	if err := s.auth.Reauthenticate(r.Context(), auth.AdminFromContext(r.Context()).ID, c.Password, c.TOTP); err != nil {
		failure(w, 403, "Проверьте пароль и код двухфакторной защиты. Для нового действия нужен свежий код.")
		return false
	}
	return true
}
func (s *Server) workspaceRoutes(m *http.ServeMux) {
	s.mux.HandleFunc("/api/v1/workspace/mcp", s.mcp)
	s.mux.HandleFunc("GET /api/v1/auth/providers", s.telegramStatus)
	s.mux.HandleFunc("GET /api/v1/workspace/telegram/status", s.telegramStatus)
	s.mux.HandleFunc("POST /api/v1/workspace/telegram/login", s.telegramBegin)
	s.mux.HandleFunc("GET /api/v1/workspace/telegram/callback", s.telegramCallback)
	s.mux.HandleFunc("POST /api/v1/workspace/telegram/finish", s.telegramFinish)
	m.HandleFunc("GET /api/v1/workspace/checklist", s.workspaceChecklist)
	m.HandleFunc("GET /api/v1/workspace/telegram", s.telegramSettings)
	m.HandleFunc("POST /api/v1/workspace/telegram", s.telegramSettings)
	m.HandleFunc("POST /api/v1/workspace/telegram/link", s.telegramBegin)
	m.HandleFunc("POST /api/v1/workspace/telegram/unlink", s.telegramUnlink)
	m.HandleFunc("GET /api/v1/workspace/keys", s.workspaceKeys)
	m.HandleFunc("POST /api/v1/workspace/keys", s.workspaceKeys)
	m.HandleFunc("DELETE /api/v1/workspace/keys/{id}", s.workspaceKeys)
	m.HandleFunc("GET /api/v1/workspace/archives", s.workspaceArchives)
	m.HandleFunc("POST /api/v1/workspace/archives", s.workspaceArchives)
	m.HandleFunc("POST /api/v1/workspace/archives/{id}/restore", s.workspaceArchives)
	m.HandleFunc("GET /api/v1/workspace/fleet", s.workspaceFleet)
	m.HandleFunc("POST /api/v1/workspace/fleet", s.workspaceFleet)
	m.HandleFunc("DELETE /api/v1/workspace/fleet/{id}", s.workspaceFleet)
}

func (s *Server) workspaceAccess(r *http.Request, a *auth.Admin, project string, perms ...auth.Permission) bool {
	if a == nil || a.Status != "active" || project == "" || s.credentialBoundary.Blocked() {
		return false
	}
	for _, p := range perms {
		if !a.Can(p) {
			return false
		}
	}
	var ok bool
	err := s.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM admins a JOIN projects p ON p.id=$2
 WHERE a.id=$1 AND a.status='active' AND (a.is_bootstrap_superuser OR a.global_projects OR
 EXISTS(SELECT 1 FROM admin_projects WHERE admin_id=a.id AND project_id=p.id)))`, a.ID, project).Scan(&ok)
	return err == nil && ok
}

// Report progress from the active project, without creating sample accounts,
// subscriptions, or mutating the old tutorial's saved state.
func (s *Server) workspaceChecklist(w http.ResponseWriter, r *http.Request) {
	a := auth.AdminFromContext(r.Context())
	project := r.Header.Get("X-Axottle-Project")
	if !s.workspaceAccess(r, a, project) {
		failure(w, 403, "Проект недоступен")
		return
	}
	type step struct {
		ID   string `json:"id"`
		Done bool   `json:"done"`
	}
	steps := []step{}
	for _, q := range []struct {
		id   string
		perm auth.Permission
		sql  string
	}{
		{"connections", auth.PermRemnawaveView, "SELECT EXISTS(SELECT 1 FROM remnawave_connections WHERE project_id=$1 AND status='connected' AND (last_test_at IS NOT NULL OR last_sync_at IS NOT NULL))"},
		{"nodes", auth.PermNodesView, "SELECT EXISTS(SELECT 1 FROM agents a JOIN nodes n ON n.id=a.node_id WHERE n.project_id=$1 AND n.status NOT IN ('archived','deleted','removed') AND a.role='node' AND a.status='online' AND a.last_heartbeat_at BETWEEN now()-interval '120 seconds' AND now()+interval '30 seconds')"},
		{"flows", auth.PermUnitsView, "SELECT EXISTS(SELECT 1 FROM connection_bundles WHERE project_id=$1 AND nullif(active_version_id,'') IS NOT NULL)"},
	} {
		if !a.Can(q.perm) {
			continue
		}
		var ready bool
		if err := s.db.QueryRowContext(r.Context(), q.sql, project).Scan(&ready); err != nil {
			failure(w, 500, "Не удалось проверить проект")
			return
		}
		steps = append(steps, step{q.id, ready})
	}
	totp, err := s.auth.TOTPStatus(r.Context(), a.ID)
	if err != nil {
		failure(w, 500, "Не удалось проверить настройки входа")
		return
	}
	steps = append(steps, step{"totp", totp.Enabled})
	respond(w, 200, map[string]any{"steps": steps})
}
