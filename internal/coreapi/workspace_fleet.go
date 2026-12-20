package coreapi

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2/internal/auth"
	"github.com/looksmm/AxottleV2/internal/enrollment"
)

// Keep the eligibility predicate identical for the picker and the locked write.
const fleetEligible = ` n.status NOT IN ('archived','deleted') AND n.remnawave_deleted_at IS NULL
 AND NOT EXISTS(SELECT 1 FROM agents WHERE node_id=n.id)
 AND NOT EXISTS(SELECT 1 FROM agent_enrollment_tokens WHERE node_id=n.id AND revoked_at IS NULL AND used_at IS NULL AND expires_at>now())`

func (s *Server) FleetReady() bool {
	return s.workspace != nil && s.workspace.origin != "" && !s.credentialBoundary.Blocked()
}

func (s *Server) workspaceFleet(w http.ResponseWriter, r *http.Request) {
	a := auth.AdminFromContext(r.Context())
	project := r.Header.Get("X-Axottle-Project")
	if !s.workspaceAccess(r, a, project, auth.PermNodesView, auth.PermNodesOperate) {
		failure(w, 403, "Нужны права управления нодами проекта")
		return
	}
	ctx := r.Context()
	host := strings.TrimPrefix(s.workspace.origin, "https://")
	fail := func() {
		failure(w, 500, "Не удалось обработать заявку на подключение нод")
	}
	switch r.Method {
	case "GET":
		var nodes, status json.RawMessage
		if err := s.db.QueryRowContext(ctx, `SELECT
 (SELECT coalesce(json_agg(e),'[]') FROM (SELECT n.id,n.name FROM nodes n WHERE n.project_id=$1 AND `+fleetEligible+` ORDER BY n.name,n.id) e),
 (SELECT coalesce(json_agg(b),'[]') FROM (SELECT b.batch_id,n.name,t.expires_at,t.used_at,t.revoked_at FROM core_enrollment_batches b JOIN agent_enrollment_tokens t ON t.id=b.token_id JOIN nodes n ON n.id=t.node_id AND n.project_id=t.project_id WHERE t.project_id=$1 ORDER BY t.created_at DESC,n.name LIMIT 200) b)`, project).Scan(&nodes, &status); err != nil {
			fail()
			return
		}
		respond(w, 200, map[string]any{"nodes": nodes, "history": status, "ready": s.FleetReady()})
	case "DELETE":
		res, err := s.db.ExecContext(ctx, `UPDATE agent_enrollment_tokens t SET revoked_at=now() FROM core_enrollment_batches b WHERE b.batch_id=$1 AND t.id=b.token_id AND t.project_id=$2 AND t.used_at IS NULL AND t.revoked_at IS NULL AND t.expires_at>now()`, r.PathValue("id"), project)
		if err != nil {
			fail()
			return
		}
		n, _ := res.RowsAffected()
		s.log(r, "fleet.revoke", "batch", r.PathValue("id"))
		respond(w, 200, map[string]any{"revoked": n})
	case "POST":
		var input struct {
			confirmation
			IDs []string `json:"node_ids"`
		}
		if !decode(w, r, &input) {
			return
		}
		if !s.FleetReady() {
			failure(w, 409, "Для cloud-init задайте публичный HTTPS-адрес панели")
			return
		}
		if len(input.IDs) < 1 || len(input.IDs) > 50 {
			failure(w, 400, "Выберите от 1 до 50 нод")
			return
		}
		if !s.confirmWorkspace(w, r, input.confirmation) {
			return
		}
		sort.Strings(input.IDs)
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			fail()
			return
		}
		defer tx.Rollback()
		batch := opaque(16)
		expires := time.Now().UTC().Add(60 * time.Minute)
		files := []map[string]string{}
		for _, id := range input.IDs {
			var name string
			if tx.QueryRowContext(ctx, "SELECT name FROM nodes WHERE id=$1 AND project_id=$2 FOR UPDATE", id, project).Scan(&name) != nil {
				failure(w, 409, "Проверьте выбранные ноды")
				return
			}
			var free bool
			if err = tx.QueryRowContext(ctx, "SELECT "+fleetEligible+" FROM nodes n WHERE n.id=$1", id).Scan(&free); err != nil {
				fail()
				return
			}
			if !free {
				failure(w, 409, "Нода недоступна, уже подключена или ожидает подключения. Обновите список.")
				return
			}
			token, tid := "axe_"+opaque(24), enrollment.BatchPrefix+opaque(12)
			cmd := enrollment.Command(host, id, token)
			if cmd == "" {
				failure(w, 400, "Проверьте адрес панели и ID ноды")
				return
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO agent_enrollment_tokens(id,node_id,token_hash,token_prefix,expires_at,created_by,role,token_kind,project_id) VALUES($1,$2,$3,$4,$5,$6,'node','single',$7)`, tid, id, digestToken(token), token[:12], expires, a.Username, project)
			if err != nil {
				fail()
				return
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO core_enrollment_batches(token_id,batch_id,admin_id) VALUES($1,$2,$3)", tid, batch, a.ID); err != nil {
				fail()
				return
			}
			argv, _ := json.Marshal([]string{"bash", "-ec", cmd})
			files = append(files, map[string]string{"node_id": id, "name": name, "cloud_init": "#cloud-config\npackages: [ca-certificates, curl, bash]\nruncmd:\n  - " + string(argv) + "\n"})
		}
		if tx.Commit() != nil {
			fail()
			return
		}
		s.log(r, "fleet.issue", "batch", batch)
		respond(w, 201, map[string]any{"batch_id": batch, "expires_at": expires, "files": files})
	}
}
