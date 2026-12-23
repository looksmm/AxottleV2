package nativeengine

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"github.com/looksmm/AxottleV2-engine/runtime/availabilitystore"
	"github.com/looksmm/AxottleV2-sdk/availability"
)

type availabilityScopeView struct {
	availabilitystore.PeerScope
	Peers  []availabilitystore.PeerOption `json:"peers"`
	Manage bool                           `json:"can_manage"`
}

func (a *APIPlane) availabilityScope(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	project, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	write := r.Method == http.MethodPost
	allowed := func(o *Operator) bool {
		return o.Can("nodes.view") && o.Can("health.view") && (!write || o.Can("health.manage"))
	}
	fail := func(status int, msg string) { writeJSON(w, status, map[string]string{"error": msg}) }
	if !allowed(op) {
		fail(403, "Недостаточно прав для настройки доступности.")
		return
	}
	var q struct {
		Project  string                  `json:"project"`
		Node     string                  `json:"node_id"`
		Revision *int64                  `json:"revision"`
		Policy   availability.PeerPolicy `json:"policy"`
	}
	switch r.Method {
	case http.MethodGet:
		q.Node = r.URL.Query().Get("node_id")
	case http.MethodPost:
		if !strictJSONBody(r, &q, 256<<10) || q.Project != project || q.Revision == nil || *q.Revision < 0 ||
			q.Policy.Countries == nil || q.Policy.Overrides == nil || !q.Policy.Valid() {
			fail(400, "Проверьте проект и правила доступности.")
			return
		}
	default:
		w.Header().Set("Allow", "GET, POST")
		fail(405, "Метод не поддерживается.")
		return
	}
	if !agentIDPattern.MatchString(q.Node) || len(r.URL.Query()["node_id"]) > 1 || (r.URL.Query().Has("node_id") && r.URL.Query().Get("node_id") != q.Node) {
		fail(400, "Укажите одну ноду.")
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	scope, name, peers, err := availabilitystore.LoadPeerScope(ctx, tx, project, q.Node, write)
	if errors.Is(err, sql.ErrNoRows) {
		fail(404, "Нода недоступна для проверок с других нод.")
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	current, _, ok := a.authenticateOperator(r, tx)
	if !ok || current.ID != op.ID || !current.allowsResource(r, project) || !allowed(current) {
		fail(403, "Недостаточно прав для настройки доступности.")
		return
	}
	if write {
		if *q.Revision != scope.Revision {
			fail(409, "Правила уже изменились. Обновите список.")
			return
		}
		if !availabilitystore.ValidPolicy(q.Policy, peers, scope.Policy) {
			fail(400, "Проверьте страны и источники измерений.")
			return
		}
		slices.Sort(q.Policy.Countries)
		scope.Policy = q.Policy
		scope.Revision++
		if err = availabilitystore.SavePeerScope(ctx, tx, scope, name, current.Username); err != nil {
			storageFailure(w)
			return
		}
	}
	if tx.Commit() != nil {
		storageFailure(w)
		return
	}
	// Do not expose IDs of sources that have left the project.
	ids := make(map[string]bool, len(peers))
	for _, peer := range peers {
		ids[peer.ID] = true
	}
	for id := range scope.Policy.Overrides {
		if !ids[id] {
			delete(scope.Policy.Overrides, id)
		}
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, availabilityScopeView{PeerScope: scope, Peers: peers, Manage: current.Can("health.manage")})
}
