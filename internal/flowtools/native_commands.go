package flowtools

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
)

// NativeCommands is the command service for the embedded Engine. Adapters
// for the paired engine do not participate in its authorization or fallback.
type NativeCommands struct {
	Service *LocalReality
	Read    Reader
}

func (c NativeCommands) Rollout(w http.ResponseWriter, r *http.Request) bool {
	return c.Service.PoolRollout(w, r, c.Read)
}
func (c NativeCommands) Compile(w http.ResponseWriter, r *http.Request, project, flow string) {
	var raw []byte
	var err error
	var ok bool
	if r.Method == http.MethodGet {
		raw, ok, err = readCompilePlan(r.Context(), c.Service.Database, project, flow)
		if !ok && err == nil {
			response(w, 200, map[string]any{"bundle_id": flow, "status": "draft", "issues": []any{}, "requires_compile": true})
			return
		}
	}
	if r.Method == http.MethodPost {
		raw, ok, err = c.Service.compileFlowFromDB(r, c.Read, project, flow)
	}
	switch {
	case errors.Is(err, errStaleDraft):
		response(w, 409, map[string]string{"code": "flow.draft_changed", "error": err.Error()})
	case err != nil:
		log.Printf("compile flow=%s: %v", flow, err)
		response(w, 503, map[string]string{"error": "Не удалось прочитать или собрать текущий черновик Flow."})
	case !ok:
		// A newly created canvas only has the gateway and Internet. Distinguish it
		// from graphs that contain unsupported blocks without storing a fake plan.
		var blank bool
		if r.Method == http.MethodPost && c.Service.Database != nil {
			err = c.Service.Database.QueryRowContext(r.Context(), `SELECT EXISTS(
             SELECT FROM connection_bundles b JOIN flow_graphs g ON g.bundle_id=b.id AND g.version_id=b.draft_version_id
             WHERE b.id=$1 AND b.project_id=$2 AND NOT EXISTS(
               SELECT FROM flow_blocks f WHERE f.graph_id=g.id AND f.type NOT IN ('gateway_root','internet')
             ))`, flow, project).Scan(&blank)
			if err == nil && blank {
				response(w, 422, map[string]string{"code": "flow.empty_graph", "error": "В черновике пока нет маршрута. Добавьте вход и соедините блоки в Flow Studio."})
				return
			}
		}
		response(w, 422, map[string]string{"code": "flow.unsupported_graph", "error": "Нет черновика или в схеме есть неподдерживаемые блоки. Проверьте входы и состав пулов."})
	default:
		w.Header().Set("X-Axottle-Compiler", "direct-go")
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			raw = directCanvasIssues(raw)
		}
		_, _ = w.Write(raw)
	}
}
func (c NativeCommands) Apply(w http.ResponseWriter, r *http.Request, project, flow, actor string) {
	var req applyInput
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<10))
	if err != nil || json.Unmarshal(body, &req) != nil || !req.valid() {
		response(w, 400, map[string]string{"code": "flow.invalid_plan", "error": "Укажите ID и ревизию плана Flow."})
		return
	}
	if actor == "" {
		response(w, 403, map[string]string{"error": "operator required"})
		return
	}
	handled, err := c.Service.trySharedTransitApply(r, c.Read, w, project, flow, req.Plan, req.Revision, actor, r.Header.Get("X-Request-ID"), req.PoolUpdate)
	if err != nil {
		writeApplyError(w, flow, req.Plan, err)
		return
	}
	if !handled {
		response(w, 422, map[string]string{"code": "flow.unsupported_graph", "error": "Схема не поддерживается текущим Engine. Пересоберите план."})
	}
}

var errStaleDraft = errors.New("Во время проверки изменился черновик. Пересоберите план.")

func lockCompileInput(ctx context.Context, tx *sql.Tx, in dcCompileInput) error {
	var same bool
	err := tx.QueryRowContext(ctx, `SELECT b.updated_at=$4 AND g.updated_at=$5 AND b.draft_version_id=$6
 FROM connection_bundles b JOIN flow_graphs g ON g.bundle_id=b.id AND g.version_id=b.draft_version_id
 WHERE b.project_id=$1 AND b.id=$2 AND g.id=$3 FOR UPDATE OF b,g`, in.Bundle.ProjectID, in.Bundle.ID, in.GraphID, in.BundleUpdated, in.GraphUpdated, in.Bundle.DraftVersionID).Scan(&same)
	if err == sql.ErrNoRows || err == nil && !same {
		return errStaleDraft
	}
	return err
}
