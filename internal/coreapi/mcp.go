package coreapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2/internal/auth"
	"github.com/looksmm/AxottleV2/internal/version"
)

func (s *Server) workspaceKeys(w http.ResponseWriter, r *http.Request) {
	a := auth.AdminFromContext(r.Context())
	project := r.Header.Get("X-Axottle-Project")
	if !s.workspaceAccess(r, a, project, auth.PermNodesView, auth.PermUnitsView) {
		failure(w, 403, "Нужен доступ к нодам и Flow проекта")
		return
	}
	ctx := r.Context()
	switch r.Method {
	case "GET":
		var rows json.RawMessage
		if err := s.db.QueryRowContext(ctx, `SELECT coalesce(json_agg(k),'[]') FROM (SELECT id,label,created_at,expires_at,last_used_at FROM core_mcp_access WHERE admin_id=$1 AND project_id=$2 AND revoked_at IS NULL AND expires_at>now() ORDER BY created_at DESC) k`, a.ID, project).Scan(&rows); err != nil {
			failure(w, 500, "Не удалось получить список ключей")
			return
		}
		respond(w, 200, map[string]any{"keys": rows})
	case "DELETE":
		res, err := s.db.ExecContext(ctx, "UPDATE core_mcp_access SET revoked_at=now() WHERE id=$1 AND admin_id=$2 AND project_id=$3 AND revoked_at IS NULL", r.PathValue("id"), a.ID, project)
		if err != nil {
			failure(w, 500, "Не удалось отозвать ключ")
			return
		}
		if n, _ := res.RowsAffected(); n != 1 {
			failure(w, 404, "Ключ не найден")
			return
		}
		s.log(r, "mcp.revoke", "mcp", r.PathValue("id"))
		respond(w, 200, map[string]bool{"revoked": true})
	case "POST":
		var req struct {
			confirmation
			Label string `json:"label"`
			Days  int    `json:"days"`
		}
		if !decode(w, r, &req) {
			return
		}
		req.Label = strings.TrimSpace(req.Label)
		if req.Label == "" || len([]rune(req.Label)) > 80 || req.Days < 1 || req.Days > 90 {
			failure(w, 400, "Укажите имя и срок от 1 до 90 дней")
			return
		}
		if !s.confirmWorkspace(w, r, req.confirmation) {
			return
		}
		raw, id := "axm_"+opaque(32), opaque(16)
		exp := time.Now().UTC().Add(time.Duration(req.Days) * 24 * time.Hour)
		_, err := s.db.ExecContext(ctx, `INSERT INTO core_mcp_access (id,admin_id,project_id,token_hash,label,expires_at) VALUES($1,$2,$3,$4,$5,$6)`, id, a.ID, project, digestToken(raw), req.Label, exp)
		if err != nil {
			failure(w, 500, "Не удалось создать ключ")
			return
		}
		s.log(r, "mcp.issue", "mcp", id)
		respond(w, 201, map[string]any{"id": id, "token": raw, "expires_at": exp})
	}
}

type rpcObject = map[string]any
type rpcRequest struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func validRPCID(id json.RawMessage) bool {
	if len(id) == 0 || len(id) > 256 {
		return false
	}
	if id[0] == '"' {
		return json.Valid(id)
	}
	var n int64
	return string(id) != "null" && json.Unmarshal(id, &n) == nil
}

// Stateless Streamable HTTP. A panel cookie never authenticates an MCP call.
// The two queries intentionally expose neither IPs, secrets nor graph contents.
func (s *Server) mcp(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	if r.Header.Get("Origin") != "" && !s.sessions.SameOriginRequest(r) {
		failure(w, 403, "invalid origin")
		return
	}
	v := r.Header.Get("MCP-Protocol-Version")
	if v != "" && !supportedProtocol(v) {
		failure(w, 400, "unsupported protocol")
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	var admin, project, id string
	ctx := r.Context()
	if !ok || len(token) != 68 || !strings.HasPrefix(token, "axm_") || s.db.QueryRowContext(ctx, `SELECT admin_id,project_id,id FROM core_mcp_access WHERE token_hash=$1 AND revoked_at IS NULL AND expires_at>now() AND created_at>$2`, digestToken(token), s.credentialBoundary.Epoch()).Scan(&admin, &project, &id) != nil {
		w.Header().Set("WWW-Authenticate", `Bearer realm="Axottle"`)
		failure(w, 401, "invalid bearer")
		return
	}
	a, err := s.auth.GetAccount(ctx, admin)
	if err != nil || !s.workspaceAccess(r, a, project, auth.PermNodesView, auth.PermUnitsView) {
		failure(w, 403, "access denied")
		return
	}
	var q rpcRequest
	if !decode(w, r, &q) {
		return
	}
	if q.Version != "2.0" || q.Method == "" {
		failure(w, 400, "invalid request")
		return
	}
	if len(q.ID) == 0 && strings.HasPrefix(q.Method, "notifications/") {
		w.WriteHeader(202)
		return
	}
	if !validRPCID(q.ID) {
		failure(w, 400, "invalid id")
		return
	}
	_, _ = s.db.ExecContext(ctx, "UPDATE core_mcp_access SET last_used_at=now() WHERE id=$1 AND (last_used_at IS NULL OR last_used_at<now()-interval '1 minute')", id)
	result := func(v any) { respond(w, 200, rpcObject{"jsonrpc": "2.0", "id": q.ID, "result": v}) }
	fail := func(code int, msg string) {
		respond(w, 200, rpcObject{"jsonrpc": "2.0", "id": q.ID, "error": rpcObject{"code": code, "message": msg}})
	}
	switch q.Method {
	case "initialize":
		var params struct {
			Protocol string `json:"protocolVersion"`
		}
		if json.Unmarshal(q.Params, &params) != nil || params.Protocol == "" {
			fail(-32602, "protocolVersion required")
			return
		}
		if !supportedProtocol(params.Protocol) {
			params.Protocol = "2025-06-18"
		}
		result(rpcObject{"protocolVersion": params.Protocol, "capabilities": rpcObject{"tools": rpcObject{}}, "serverInfo": rpcObject{"name": "axottle", "version": version.Current()}})
	case "ping":
		result(rpcObject{})
	case "tools/list":
		tools := []rpcObject{}
		for _, n := range []string{"nodes", "flows"} {
			tools = append(tools, rpcObject{"name": n, "description": "List up to 200 project " + n + " with status", "inputSchema": rpcObject{"type": "object", "properties": rpcObject{}, "additionalProperties": false}, "annotations": rpcObject{"readOnlyHint": true}})
		}
		result(rpcObject{"tools": tools})
	case "tools/call":
		var p struct {
			Name      string
			Arguments rpcObject
		}
		if json.Unmarshal(q.Params, &p) != nil || len(p.Arguments) > 0 {
			fail(-32602, "no arguments accepted")
			return
		}
		var query string
		switch p.Name {
		case "nodes":
			query = "SELECT id,name,status,agent_status FROM nodes WHERE project_id=$1 ORDER BY name,id LIMIT 200"
		case "flows":
			query = "SELECT id,name,status FROM connection_bundles WHERE project_id=$1 ORDER BY name,id LIMIT 200"
		default:
			fail(-32602, "unknown tool")
			return
		}
		var data string
		if s.db.QueryRowContext(ctx, "SELECT coalesce(json_agg(t),'[]')::text FROM ("+query+") t", project).Scan(&data) != nil {
			fail(-32603, "query failed")
			return
		}
		result(rpcObject{"content": []rpcObject{{"type": "text", "text": data}}})
	default:
		fail(-32601, "method not found")
	}
}
func supportedProtocol(v string) bool {
	return v == "2025-03-26" || v == "2025-06-18" || v == "2025-11-25"
}
