package nativeengine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-sdk/botpoll"
	"github.com/looksmm/AxottleV2/internal/franchise"
)

func (a *APIPlane) franchises() franchise.Service {
	return franchise.Service{Replies: a.franchiseReplies, Billing: a.franchiseBilling, DB: a.db, Vault: a.Secrets, Resolve: a.resolveRemnawaveConn}
}
func (a *APIPlane) FranchisesUnavailable() bool {
	return a.franchiseOffline.Load()
}

func (a *APIPlane) FranchiseDeviceHook(w http.ResponseWriter, r *http.Request, id string) {
	if a.FranchisesUnavailable() {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	a.franchises().DeviceWebhook(w, r, id)
}

func (a *APIPlane) FranchiseStore(w http.ResponseWriter, r *http.Request) {
	if a.FranchisesUnavailable() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "franchises_unavailable"})
		return
	}
	a.franchises().Store(w, r)
}

func (a *APIPlane) StartFranchises(ctx context.Context) {
	s := a.franchises()
	if s.Vault == nil {
		return
	}
	// Do not accept credentials from a restored snapshot until the schema
	// transaction commits. A transient lock must not require restarting Core.
	a.franchiseOffline.Store(true)
	start := func() bool {
		init, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		if s.Init(init) != nil || ctx.Err() != nil {
			return false
		}
		go s.Run(ctx)
		go func() {
			if err := s.EnsureOrderIndexes(ctx); err != nil && ctx.Err() == nil {
				log.Print("franchises: check optional order indexes")
			}
		}()
		a.franchiseOffline.Store(false)
		return true
	}
	if !start() && ctx.Err() == nil {
		log.Print("franchises: schema unavailable, retrying")
		go func() {
			for delay := 2 * time.Second; ; delay = min(delay*2, time.Minute) {
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
					if start() {
						log.Print("franchises: initialization recovered")
						return
					}
				}
			}
		}()
	}
}
func (a *APIPlane) franchisePanel(w http.ResponseWriter, r *http.Request, path string) {
	w.Header().Set("Cache-Control", "private, no-store")
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	pid := r.Header.Get("X-Axottle-Project")
	canManage := func(who *Operator) bool {
		return pid != "" && who.allowsResource(r, pid) && who.Can("remnawave.manage") && who.Can("subscribers.manage") && who.Can("nodes.operate") && who.Can("settings.manage")
	}
	if !canManage(op) {
		fail(403, "Нужны права управления настройками, подписчиками, Remnawave и нодами проекта.")
		return
	}
	s := a.franchises()
	ctx := r.Context()
	if a.FranchisesUnavailable() {
		fail(503, "Франшизы ещё не запущены. Повторите запрос позже.")
		return
	}
	if s.Vault == nil {
		fail(503, "Хранилище секретов недоступно.")
		return
	}
	result := map[string]any{"project": pid, "canBill": op.IsBootstrapSuperuser}
	// Only the installation owner may set prices, bind partners, change
	// payment credentials or publish an alternative configuration.
	if r.Method == "POST" && !op.IsBootstrapSuperuser {
		fail(403, "Управлять франшизой может только главный администратор панели.")
		return
	}
	if r.Method == "GET" {
		switch path {
		case "", "status":
			rows, e := a.db.QueryContext(ctx, `SELECT n.id,n.name,n.node_type='bot_runner',EXISTS(SELECT FROM agents a WHERE a.node_id=n.id AND a.role='node' AND a.status='online' AND a.last_heartbeat_at>now()-interval '2 minutes' AND a.capabilities_json->>'can_franchise_bot'='true')
 FROM nodes n WHERE n.project_id=$1 AND n.management_mode='axottle_managed' AND n.status='active' AND n.node_type<>'subscription' ORDER BY n.name`, pid)
			if e != nil {
				fail(503, "Не удалось получить ноды.")
				return
			}
			defer rows.Close()
			type node struct {
				ID, Name    string
				Ready, Bots bool
			}
			nodes := []node{}
			for rows.Next() {
				var v node
				if rows.Scan(&v.ID, &v.Name, &v.Bots, &v.Ready) != nil {
					fail(503, "Ошибка чтения ноды.")
					return
				}
				nodes = append(nodes, v)
			}
			if rows.Err() != nil {
				fail(503, "Не удалось получить все ноды.")
				return
			}
			result["nodes"] = nodes
			if path == "status" {
				items, err := s.Status(ctx, pid)
				if err != nil {
					fail(503, "Не удалось обновить состояние ботов.")
					return
				}
				result["items"] = items
				result["now"] = time.Now().UTC()
				break
			}
			services, e := s.List(ctx, pid)
			if e != nil {
				fail(503, "Не удалось получить франшизы.")
				return
			}
			connections, e := a.pageConnections(ctx, pid)
			if e != nil {
				fail(503, "Не удалось получить подключения.")
				return
			}
			if op.IsBootstrapSuperuser {
				result["edge"] = franchise.PartnerDNS(ctx, a.db, services, a.Secrets)
			}
			result["now"] = time.Now().UTC()
			result["defaults"] = franchise.Defaults()
			result["noticeTemplates"] = franchise.NoticeTemplates()
			result["icons"] = franchise.ButtonIcons()
			result["zones"] = franchise.ManagedZones(pid)
			result["items"], result["connections"] = services, connections
		case "payouts":
			if !op.IsBootstrapSuperuser {
				fail(403, "Заявки доступны владельцу платформы.")
				return
			}
			page, err := strconv.Atoi(r.URL.Query().Get("page"))
			if err != nil {
				fail(400, "Проверьте номер страницы.")
				return
			}
			out, err := s.ProjectPayouts(ctx, pid, r.URL.Query().Get("state"), page)
			if errors.Is(err, franchise.ErrAccess) {
				fail(400, "Проверьте фильтр и страницу.")
				return
			}
			if err != nil {
				fail(503, "Не удалось загрузить заявки.")
				return
			}
			result["payouts"] = out
		case "overview":
			if !op.IsBootstrapSuperuser {
				fail(403, "Расчёты доступны главному администратору.")
				return
			}
			summaries, err := s.ProjectOverview(ctx, pid)
			if err != nil {
				fail(503, "Не удалось получить сводку проекта.")
				return
			}
			result["summaries"] = summaries
		case "business":
			if !op.IsBootstrapSuperuser {
				fail(403, "Расчёты доступны главному администратору.")
				return
			}
			data, e := s.Summary(ctx, pid, r.URL.Query().Get("id"))
			if errors.Is(e, franchise.ErrAccess) {
				fail(404, "Франшиза не найдена в этом проекте.")
				return
			}
			if e != nil {
				fail(503, "Не удалось получить сводку франшизы.")
				return
			}
			result["summary"] = data
		case "catalog":
			data, e := s.Catalog(ctx, pid, r.URL.Query().Get("connection"))
			if e != nil {
				fail(502, e.Error())
				return
			}
			result["catalog"] = data
		case "report":
			data, e := s.Report(ctx, pid, r.URL.Query().Get("id"))
			if e != nil {
				fail(404, "Не удалось получить отчёт.")
				return
			}
			result["report"] = data
		default:
			fail(404, "Неизвестный раздел.")
			return
		}
	} else if r.Method == "POST" && path == "audience" {
		var in franchise.AudienceInput
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Project != pid || len(in.ID) != 32 || len(in.Action) > 16 {
			fail(400, "Проверьте параметры запроса.")
			return
		}
		value, err := s.Audience(ctx, op.ID, in)
		if err != nil {
			fail(400, err.Error())
			return
		}
		a.recordAudit(ctx, op, "franchise.audience."+in.Action, "franchise", in.ID, "", "Аудитория · "+strconv.FormatInt(in.Chat, 10), true)
		result["audience"] = value
	} else if r.Method == "POST" && path == "banner" && (r.Header.Get("Content-Type") == "image/jpeg" || r.Header.Get("Content-Type") == "image/x-icon") {
		id := r.URL.Query().Get("id")
		save := s.SaveBanner
		if r.Header.Get("Content-Type") == "image/x-icon" {
			save = s.SaveIcon
		}
		link, e := save(ctx, pid, id, r.URL.Query().Get("revision"), r.Body)
		if e != nil {
			fail(422, "Проверить баннер или привязку домена не удалось.")
			return
		}
		a.recordAudit(ctx, op, "franchise.banner", "franchise", id, "", "Добавлен баннер", true)
		result["url"] = link
	} else if r.Method == "POST" && (path == "merchant-check" || path == "bot-check") {
		var in franchise.ConnectionCheck
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Project != pid || in.ID == "" || in.Revision < 1 ||
			(path == "bot-check" && in.Provider != "") || (path == "merchant-check" && (in.Provider == "" || in.Provider == "telegram")) {
			fail(400, "Проверьте параметры проверки.")
			return
		}
		if path == "bot-check" {
			in.Provider = "telegram"
		}
		err := s.CheckConnection(ctx, pid, in)
		// The request may have outlived its session or a change of owner.
		current, ok := a.requireOperator(w, r)
		if !ok {
			return
		}
		if !current.IsBootstrapSuperuser || current.ID != op.ID || !canManage(current) {
			fail(403, "Нет доступа к проверке подключения.")
			return
		}
		if errors.Is(err, franchise.ErrAccess) {
			fail(403, franchise.ErrAccess.Error())
			return
		}
		a.recordAudit(ctx, op, "franchise."+path, "franchise", in.ID, "", "Проверка подключения франшизы", err == nil)
		if err != nil {
			switch {
			case errors.Is(err, franchise.ErrConflict):
				fail(409, franchise.ErrConflict.Error())
			case errors.Is(err, franchise.ErrUnavailable):
				fail(503, franchise.ErrUnavailable.Error())
			default:
				reason := franchise.ConnectionFailure(err)
				if reason == "" {
					fail(503, "Проверка временно недоступна.")
					return
				}
				writeJSON(w, 422, map[string]string{"error": err.Error(), "reason": reason})
			}
			return
		}
		result["accepted"] = true
		result["ID"] = in.ID
		result["Revision"] = in.Revision
		result["Provider"] = in.Provider
		result["checked_at"] = time.Now().UTC()
	} else if r.Method == "POST" && (path == "device-webhook" || path == "merchant" || path == "reserve" || path == "settle" || path == "cancel" || path == "reverse" || path == "recheck" || path == "dismiss") {
		var in franchise.BusinessInput
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Project != pid || in.ID == "" || in.Revision < 1 {
			fail(400, "Проверьте параметры операции.")
			return
		}
		if e := s.BusinessChange(ctx, pid, op.ID, path, in); e != nil {
			code := 422
			if errors.Is(e, franchise.ErrConflict) {
				code = 409
			}
			fail(code, e.Error())
			return
		}
		description := "Изменение расчётов франшизы"
		if path == "device-webhook" {
			description = "Настройка вебхука устройств Remnawave"
		} else if path == "dismiss" {
			description = "Подтверждено отсутствие счёта в кассе. Закрыт заказ " + in.Payment
		}
		a.recordAudit(ctx, op, "franchise."+path, "franchise", in.ID, "", description, true)
		result["accepted"] = true
	} else if r.Method == "POST" && (path == "delete-preview" || path == "delete") {
		var in franchise.DeleteInput
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Project != pid || in.ID == "" || in.Revision <= 0 {
			fail(400, "Проверьте выбранную франшизу и проект.")
			return
		}
		confirm := path == "delete"
		preview, e := s.Delete(ctx, pid, in, confirm)
		if e != nil {
			code := 422
			if errors.Is(e, franchise.ErrConflict) {
				code = 409
			} else if errors.Is(e, franchise.ErrAccess) {
				code = 403
			}
			fail(code, e.Error())
			return
		}
		if confirm {
			a.recordAudit(ctx, op, "franchise.delete", "franchise", in.ID, preview.Name, "Подтверждено удаление франшизы", true)
			result["accepted"] = true
		} else {
			result["preview"] = preview
		}
	} else if r.Method == "POST" && (path == "save" || path == "publish" || path == "pause" || path == "provision" || path == "bind" || path == "restore") {
		var input franchise.Change
		// Decode into the defaults so an explicit zero hold or zero share remains valid.
		input.Draft.Business = franchise.Business{Rate: 5000, Hold: 7}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 192<<10))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || input.Project != pid {
			fail(400, "Проверьте настройки и выбранный проект.")
			return
		}
		if input.Draft.Business.Partner == "" {
			input.Draft.Business.Rate = 0
		}
		v, e := s.Change(ctx, pid, op.ID, path, input)
		if e != nil {
			code := 422
			if errors.Is(e, franchise.ErrConflict) {
				code = 409
			} else if errors.Is(e, franchise.ErrAccess) {
				code = 403
			}
			fail(code, e.Error())
			return
		}
		a.recordAudit(ctx, op, "franchise."+path, "franchise", v.ID, v.Draft.Name, "Изменение франшизы", true)
		result["item"] = v
	} else {
		fail(405, "Неверный метод.")
		return
	}
	writeJSON(w, 200, result)
}

func (a *APIPlane) HandleFranchiseAgent(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	deny := func() { writeJSON(w, 403, map[string]string{"error": "forbidden"}) }
	if a.FranchisesUnavailable() || a.agents == nil || a.Secrets == nil || r.Method != "POST" {
		deny()
		return
	}
	ident, ok := a.agents.authenticate(r)
	if !ok || ident.Role != "node" || ident.NodeID == "" {
		deny()
		return
	}
	var v botpoll.Request
	if decodeJSONLimit(r, &v, 128<<10) != nil || len(v.Session) != 40 || !agentIDPattern.MatchString(v.Session) {
		deny()
		return
	}
	// authenticate may have cached a previous credential. Recheck the
	// current enrollment before granting access to a bot or accepting events.
	key := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if len(key) < 12 {
		deny()
		return
	}
	var pid string
	ctx := r.Context()
	if a.db.QueryRowContext(ctx, `SELECT n.project_id FROM nodes n JOIN agents a ON a.node_id=n.id
 WHERE n.id=$1 AND a.id=$2 AND a.auth_token_prefix=$3 AND n.status='active' AND n.management_mode='axottle_managed' AND n.node_type<>'subscription'
 AND a.role='node' AND a.status='online' AND a.last_heartbeat_at>now()-interval '2 minutes' AND a.capabilities_json->>'can_franchise_bot'='true'`, ident.NodeID, ident.ID, key[:12]).Scan(&pid) != nil {
		deny()
		return
	}
	s := a.franchises()
	owner := ident.ID + ":" + v.Session
	switch strings.TrimPrefix(r.URL.Path, "/agent/v1/franchises/") {
	case "lease":
		res, e := s.Lease(ctx, pid, ident.NodeID, owner)
		if e != nil {
			deny()
			return
		}
		writeJSON(w, 200, res)
	case "event":
		if s.Event(ctx, pid, ident.NodeID, owner, v) != nil {
			deny()
			return
		}
		writeJSON(w, 200, struct{}{})
	default:
		deny()
	}
}

// BindFranchiseDomain performs the same operation as the panel for a
// specific, unchanged draft. It cannot publish a bot or edit Remnawave.
func (a *APIPlane) BindFranchiseDomain(ctx context.Context, domain string, rev int64) error {
	var pid, id string
	if e := a.db.QueryRowContext(ctx, `SELECT min(project_id),min(id) FROM franchise_services WHERE draft->>'Domain'=$1 AND deletion IS NULL HAVING count(*)=1`, domain).Scan(&pid, &id); e != nil {
		return franchise.ErrConflict
	}
	_, e := a.franchises().Change(ctx, pid, "local-admin", "bind", franchise.Change{ID: id, Project: pid, Revision: rev})
	return e
}
