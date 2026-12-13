package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"

	"github.com/looksmm/axottle/internal/remnapage"
	"github.com/looksmm/axottle/internal/subpage"
)

type subpageConnection struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type pageChange struct {
	Revision string            `json:"revision"`
	Settings *subpage.Settings `json:"settings"`
}

func (a *APIPlane) pageConnections(ctx context.Context, pid string) ([]subpageConnection, error) {
	rows, err := a.db.QueryContext(ctx, "SELECT id,name FROM remnawave_connections WHERE project_id=$1 ORDER BY name,id", pid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []subpageConnection{}
	for rows.Next() {
		var c subpageConnection
		if err := rows.Scan(&c.ID, &c.Name); err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}
func (a *APIPlane) handleSubscriptionPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	pid := r.Header.Get("X-Axottle-Project")
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	deploy := op.Can("subscription_page.deploy") && op.Can("remnawave.manage")
	if pid == "" || !op.allowsResource(r, pid) || !op.Can("subscription_page.view") || r.Method != "GET" && !deploy {
		fail(403, "Недостаточно прав для этой операции в выбранном проекте.")
		return
	}
	if r.Method != "GET" && r.Method != "PUT" {
		w.Header().Set("Allow", "GET, PUT")
		fail(405, "Неверный метод.")
		return
	}
	cid, id := r.URL.Query().Get("connection_id"), r.URL.Query().Get("page_id")
	ctx := r.Context()
	out := map[string]any{"project_id": pid, "deploy": deploy}
	if cid == "" && id == "" && r.Method == "GET" {
		list, err := a.pageConnections(ctx, pid)
		if err != nil {
			fail(503, "Не удалось получить подключения проекта.")
			return
		}
		out["connections"] = list
		writeJSON(w, 200, out)
		return
	}
	if cid == "" || id == "" && r.Method != "GET" {
		fail(400, "Выберите подключение и страницу.")
		return
	}
	if a.Secrets == nil {
		fail(503, "Хранилище подключений недоступно.")
		return
	}
	found, base, token, err := a.resolveRemnawaveConn(ctx, pid, cid)
	if err != nil || found != cid {
		if errors.Is(err, sql.ErrNoRows) {
			fail(404, "Подключение не найдено в проекте.")
			return
		}
		fail(503, "Проверьте подключение Remnawave.")
		return
	}
	c := remnapage.Client{Base: base, Token: token}
	out["connection_id"] = cid
	if id == "" {
		pages, err := c.List(ctx)
		if err != nil {
			fail(502, err.Error())
			return
		}
		out["pages"] = pages
		writeJSON(w, 200, out)
		return
	}
	var input pageChange
	if r.Method == "PUT" {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || input.Revision == "" || input.Settings == nil {
			fail(400, "Не переданы параметры страницы или версия.")
			return
		}
		// Serialize editor writes against the same panel, including simultaneous
		// edits by two operators that start with the same revision.
		key := remnapage.Hash([]string{base, id})
		lock := &a.pageWrites[key[0]%byte(len(a.pageWrites))]
		lock.Lock()
		defer lock.Unlock()
	}
	p, err := c.Get(ctx, id)
	if err != nil {
		fail(502, err.Error())
		return
	}
	version := func() string { return remnapage.Hash([]any{pid, cid, base, p}) }
	if r.Method == "PUT" {
		if input.Revision != version() {
			fail(409, remnapage.ErrConflict.Error())
			return
		}
		next, err := subpage.Merge(p.Config, *input.Settings)
		if err != nil {
			fail(400, err.Error())
			return
		}
		p, err = c.Update(ctx, id, remnapage.Hash(p.Config), next)
		if errors.Is(err, remnapage.ErrConflict) {
			fail(409, err.Error())
			return
		}
		if err != nil {
			fail(502, err.Error())
			return
		}
	}
	settings, err := subpage.Read(p.Config)
	if err != nil {
		fail(422, err.Error())
		return
	}
	out["revision"], out["page_id"], out["name"], out["settings"] = version(), id, p.Name, settings
	writeJSON(w, 200, out)
}

type pageWriteLocks [16]sync.Mutex
