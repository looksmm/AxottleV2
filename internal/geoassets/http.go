package geoassets

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

type flowOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type result struct {
	Templates  *templateSummary `json:"templates,omitempty"`
	Delivery   *clientOptions   `json:"delivery,omitempty"`
	Clients    object           `json:"clients,omitempty"`
	ClientAuto bool             `json:"client_auto,omitempty"`
	Routing    *routingInfo     `json:"routing,omitempty"`
	state
	Manage       bool         `json:"manage"`
	Assign       bool         `json:"assign"`
	Available    []flowOption `json:"available"`
	RussianZones string       `json:"russian_zones"`
	Recommended  Policy       `json:"recommended"`
	Rules        []any        `json:"rules"`
	Happ         string       `json:"happ,omitempty"`
}
type change struct {
	Settings  *routingSettings `json:"settings,omitempty"`
	Profile   *clientProfile   `json:"profile"`
	KeepFlows bool             `json:"keep_flows"`
	Delivery  *clientOptions   `json:"delivery,omitempty"`
	AllFlows  bool             `json:"all_flows"`
	SaveOnly  bool             `json:"save_only"`
	Version   int64            `json:"version"`
	Policy    Policy           `json:"policy"`
	Flows     []string         `json:"flows"`
	SiteHash  string           `json:"site_hash"`
	IPHash    string           `json:"ip_hash"`
}

func send(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
func problem(w http.ResponseWriter, code int, message string) {
	send(w, code, map[string]string{"error": message})
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		problem(w, 400, "Некорректное тело запроса.")
		return false
	}
	return true
}
func unavailable(w http.ResponseWriter) {
	problem(w, 503, "Не удалось получить настройки GeoAssets. Повторите запрос.")
}
func conflict(w http.ResponseWriter) {
	problem(w, 409, "Настройки уже изменились. Обновите страницу перед повторным сохранением.")
}
func options(ctx context.Context, db *sql.DB, project string) ([]flowOption, error) {
	out := []flowOption{}
	var exists bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('connection_bundles') IS NOT NULL`).Scan(&exists); err != nil || !exists {
		return out, err
	}
	rows, err := db.QueryContext(ctx, `SELECT id,coalesce(nullif(display_name,''),name) FROM connection_bundles WHERE project_id=$1 ORDER BY 2,1`, project)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var f flowOption
		if err = rows.Scan(&f.ID, &f.Name); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

var schemaLock sync.Mutex

func ensure(ctx context.Context, db *sql.DB) error {
	schemaLock.Lock()
	defer schemaLock.Unlock()
	_, err := db.ExecContext(ctx, schema+";"+clientSchema+";"+deliverySchema+";"+templateSchema)
	return err
}
func Serve(w http.ResponseWriter, r *http.Request, db *sql.DB, project, actor, action string, can func(string) bool, routing *Routing) {
	w.Header().Set("Cache-Control", "private, no-store")
	manage := can("geo_assets.manage")
	assign := manage && can("connection_units.edit")
	if !can("geo_assets.view") || r.Method != "GET" && !manage {
		problem(w, 403, "Недостаточно прав GeoAssets.")
		return
	}
	if action == "templates" {
		if !assign || !canPublish(can) || !can("connection_units.view") {
			problem(w, 403, "Недостаточно прав для синхронизации шаблонов Flow.")
			return
		}
		routing.syncSelected(w, r, db, project)
		return
	}
	if action == "clients" {
		routing.serveClients(w, r, db, project, can)
		return
	}
	if action == "routing" {
		routing.serve(w, r, db, project, actor, can)
		return
	}
	if action == "check" {
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		var input struct {
			Tag string `json:"tag"`
		}
		if !decode(w, r, &input) {
			return
		}
		rel, err := Check(r.Context(), strings.TrimSpace(input.Tag))
		if err != nil {
			problem(w, 422, err.Error())
			return
		}
		send(w, 200, rel)
		return
	}
	if action != "direct" && action != "preview" {
		http.NotFound(w, r)
		return
	}
	if action == "preview" && r.Method != "POST" || action == "direct" && r.Method != "GET" && r.Method != "PUT" {
		w.WriteHeader(405)
		return
	}
	ctx := r.Context()
	if ensure(ctx, db) != nil {
		unavailable(w)
		return
	}
	saved, err := read(ctx, db, project)
	if err != nil {
		unavailable(w)
		return
	}
	split := saved.Settings != nil
	saved.editor()
	res := result{state: saved, Manage: manage, Assign: assign, Available: []flowOption{}, Recommended: Recommended(), RussianZones: RussianZones}
	if can("connection_units.view") || can("connection_units.edit") {
		res.Available, err = options(ctx, db, project)
		if err != nil {
			unavailable(w)
			return
		}
	} else {
		res.Flows = []string{}
	}
	if canPublish(can) && routing != nil && routing.Secrets != nil {
		res.Delivery, err = readDelivery(ctx, db, project)
		if err != nil {
			unavailable(w)
			return
		}
	}
	if saved.AllFlows && assign {
		res.Flows = []string{}
		for _, f := range res.Available {
			res.Flows = append(res.Flows, f.ID)
		}
	}
	if (saved.AllFlows || len(saved.Flows) > 0) && !assign {
		res.Manage = false
	}
	canDefault := assign && canPublish(can) && routing != nil && routing.Resolve != nil
	if saved.Policy.Default && !canDefault {
		res.Manage = false
	}
	if r.Method == "GET" {
		if saved.Policy.Default && assign {
			summary := &templateSummary{}
			e := db.QueryRowContext(ctx, "SELECT total,changed FROM core_geo_template_sync WHERE project_id=$1 AND version=$2", project, saved.Version).Scan(&summary.Total, &summary.Changed)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				unavailable(w)
				return
			}
			summary.Current = e == nil
			res.Templates = summary
		}
		if saved.Release == nil {
			res.Routing = routing.info(ctx, db, project, "", can)
		}
		if saved.Release != nil {
			res.Rules = saved.Policy.Rules()
			res.Happ = saved.happ()
			res.Routing = routing.info(ctx, db, project, res.Happ, can)
			pub, err := getPublication(ctx, db, project)
			if err != nil {
				unavailable(w)
				return
			}
			if pub != nil {
				res.ClientAuto = pub.Options.Auto
				if canPublish(can) {
					res.Clients = pub.info(saved)
				}
			}
		}
		send(w, 200, res)
		return
	}
	var input change
	if !decode(w, r, &input) {
		return
	}
	if input.Version != saved.Version {
		conflict(w)
		return
	}
	if input.Profile != nil {
		if e := input.Profile.normalize(); e != nil {
			problem(w, 400, e.Error())
			return
		}
		res.Profile = *input.Profile
	}
	if input.Settings != nil {
		if !canDefault {
			problem(w, 403, "Нужны права изменения Flow и публикации подписок.")
			return
		}
		catalog, e := input.derive(saved, res.Profile)
		if e != nil {
			problem(w, 400, e.Error())
			return
		}
		res.Settings, res.Catalog = input.Settings, catalog
	} else {
		if split || input.Policy.RoutesOff || input.Policy.Layered {
			problem(w, 409, "В проекте раздельная маршрутизация. Обновите интерфейс.")
			return
		}
		res.Settings, res.Catalog = nil, nil
	}
	if saved.Policy.Default && !input.Policy.Default {
		problem(w, 409, "В проекте используется Default. Обновите страницу для редактирования.")
		return
	}
	if input.Policy.Default {
		if !canDefault {
			problem(w, 403, "Нужны права изменения Flow и публикации подписок.")
			return
		}
		if !input.AllFlows || input.KeepFlows || len(input.Flows) != 0 {
			problem(w, 400, "Default применяется ко всем Flow проекта.")
			return
		}
		if !input.Policy.RoutesOff {
			input.Policy.Strategy = res.Profile.Strategy
		}
	}
	if input.KeepFlows {
		if input.AllFlows || input.Flows != nil {
			problem(w, 400, "Некорректный выбор шаблонов.")
			return
		}
		input.AllFlows = saved.AllFlows
		input.Flows = slices.Clone(saved.Flows)
	}
	if input.Delivery != nil {
		if !canPublish(can) || routing == nil || routing.Secrets == nil {
			problem(w, 403, errDenied.Error())
			return
		}
		if e := input.Delivery.normalizeDraft(); e != nil {
			problem(w, 400, e.Error())
			return
		}
		res.Delivery = input.Delivery
	}
	if !assign && (saved.AllFlows || input.AllFlows || len(saved.Flows) != 0 || len(input.Flows) != 0) {
		problem(w, 403, "Для изменения Direct в Flow нужно право connection_units.edit.")
		return
	}
	if input.AllFlows {
		input.Flows = []string{}
		for _, f := range res.Available {
			input.Flows = append(input.Flows, f.ID)
		}
	}
	res.AllFlows = input.AllFlows
	if !input.AllFlows && len(input.Flows) > 512 {
		problem(w, 400, "Слишком много конфигов.")
		return
	}
	if input.Flows == nil {
		input.Flows = []string{}
	}
	for i, id := range input.Flows {
		if slices.Contains(input.Flows[:i], id) || !slices.ContainsFunc(res.Available, func(f flowOption) bool { return f.ID == id }) {
			problem(w, 400, "Выберите конфиги текущего проекта без повторов.")
			return
		}
	}
	rel := saved.Release
	if input.Policy.Inline() {
		rel = &Release{Tag: InlineTag}
		if input.Delivery != nil {
			input.Delivery.Updates = false
		}
	} else if input.Settings != nil {
		rel = res.Catalog
	} else if saved.Policy.Inline() {
		problem(w, 409, "В проекте уже отключены геобазы. Обновите страницу.")
		return
	} else if rel == nil || rel.Tag != input.Policy.Tag || !rel.matches(input) {
		rel = cached(input.Policy.Tag)
	}
	if rel == nil || (!input.Policy.Inline() || input.Settings == nil) && !rel.matches(input) {
		problem(w, 409, "Проверьте оба файла выбранной версии ещё раз.")
		return
	}
	if err = input.Policy.Normalize(rel); err != nil {
		problem(w, 400, err.Error())
		return
	}
	res.Release = rel
	res.Policy = input.Policy
	res.Flows = input.Flows
	res.Rules = res.Policy.Rules()
	res.Happ = res.happ()
	var plan []templateUpdate
	if input.Policy.Default {
		// Use the same project lock as Flow Apply, including during read-back.
		bounded, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		ctx = bounded
		lock, e := templateLock(ctx, db, project)
		if e != nil {
			problem(w, 409, e.Error())
			return
		}
		defer lock.Rollback()
		plan, e = routing.templatePlan(ctx, lock, res.state, nil)
		if e != nil {
			problem(w, 409, e.Error())
			return
		}
		res.Templates = &templateSummary{Total: len(plan)}
		for _, u := range plan {
			if digest(u.before) != digest(u.after) {
				res.Templates.Changed++
			}
		}
	}
	if input.Settings != nil {
		// Fail before updating any Xray template if the existing automatic
		// publication cannot compile the new Direct providers.
		pub, e := getPublication(ctx, db, project)
		if e != nil {
			unavailable(w)
			return
		}
		if pub != nil && !pub.current(res.state) && pub.Options.Auto {
			if pub.Pending {
				problem(w, 409, "Сначала завершите откат публикации.")
				return
			}
			if _, e = pub.Options.compile(ctx, res.state); e != nil {
				problem(w, 409, e.Error())
				return
			}
		}
	}
	if action == "preview" {
		send(w, 200, res)
		return
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		unavailable(w)
		return
	}
	defer tx.Rollback()
	raw, _ := json.Marshal(rel)
	doc := directDocument{Policy: input.Policy, Profile: res.Profile, Settings: input.Settings}
	if res.Policy.Inline() {
		doc.Standby = res.Catalog
	}
	rules, _ := json.Marshal(doc)
	ids, _ := json.Marshal(input.Flows)
	if input.AllFlows {
		ids, _ = json.Marshal(append(slices.Clone(input.Flows), "*"))
	}
	if saved.Version == 0 {
		err = tx.QueryRowContext(ctx, `INSERT INTO core_geo_direct(project_id,version,release,policy,flows,edited_by) VALUES($1,1,$2,$3,$4,$5)
 ON CONFLICT(project_id) DO NOTHING RETURNING version,updated_at`, project, string(raw), string(rules), string(ids), actor).Scan(&res.Version, &res.Updated)
	} else {
		err = tx.QueryRowContext(ctx, `UPDATE core_geo_direct SET version=version+1,release=$2,policy=$3,flows=$4,edited_by=$5,updated_at=now() WHERE project_id=$1 AND version=$6 RETURNING version,updated_at`, project, string(raw), string(rules), string(ids), actor, saved.Version).Scan(&res.Version, &res.Updated)
	}
	if errors.Is(err, sql.ErrNoRows) {
		conflict(w)
		return
	}
	if err != nil {
		unavailable(w)
		return
	}
	// Only changed bindings or rules invalidate the published client settings.
	// Rechecking the same files leaves applied Flows alone.
	affected := []string{}
	for _, f := range res.Available {
		before, after := saved.AllFlows || slices.Contains(saved.Flows, f.ID), input.AllFlows || slices.Contains(input.Flows, f.ID)
		if before != after || after && !saved.Policy.Equal(&input.Policy) {
			affected = append(affected, f.ID)
		}
	}
	if !input.Policy.Default && len(affected) > 0 {
		changed, err := tx.ExecContext(ctx, `UPDATE connection_bundles SET
 status=CASE WHEN status='applied' THEN 'ready_to_apply' ELSE status END,
 work_state=CASE WHEN work_state='applied' THEN 'dirty' ELSE work_state END,
 updated_at=now() WHERE project_id=$1 AND id=ANY($2::text[])`, project, affected)
		if err != nil {
			unavailable(w)
			return
		}
		if n, err := changed.RowsAffected(); err != nil || n != int64(len(affected)) {
			conflict(w)
			return
		}
	}
	if input.Delivery != nil {
		opts, _ := json.Marshal(input.Delivery)
		if _, e := tx.ExecContext(ctx, "INSERT INTO core_geo_delivery(project_id,options) VALUES($1,$2) ON CONFLICT(project_id) DO UPDATE SET options=excluded.options", project, string(opts)); e != nil {
			unavailable(w)
			return
		}
	}
	pub, err := getPublication(ctx, tx, project)
	if err != nil {
		unavailable(w)
		return
	}
	clientSync := pub != nil && pub.Options.Auto && !pub.current(res.state)
	if clientSync {
		if !canPublish(can) || routing == nil || routing.Secrets == nil {
			problem(w, 403, errDenied.Error())
			return
		}
		if pub.Pending {
			problem(w, 409, "Сначала завершите откат публикации.")
			return
		}
	}
	syncNow := false
	sharedHapp := pub != nil && pub.Options.Detect && pub.Options.has("happ")
	if !res.Policy.Inline() && !input.SaveOnly && !sharedHapp && saved.Release != nil && routing != nil && routing.Secrets != nil && saved.happ() != res.Happ {
		j, e := loadJournal(ctx, routing.Secrets.WithTx(tx), project)
		if e != nil {
			unavailable(w)
			return
		}
		if j.Intent != nil {
			problem(w, 409, errUnknown.Error())
			return
		}
		syncNow = j.Active != nil && j.Active.Auto
		if syncNow && !canPublish(can) {
			problem(w, 403, "Включена синхронизация с Remnawave. "+errDenied.Error())
			return
		}
	}
	if tx.Commit() != nil {
		unavailable(w)
		return
	}
	var syncErr error
	if syncNow {
		_, syncErr = routing.execute(ctx, db, project, actor, subscriptionRequest{Version: res.Version}, true)
	}
	// Remove file delivery only once every managed template is usable without
	// those files. A failed template update leaves the last publication intact.
	if res.Templates != nil && syncErr == nil {
		syncErr = applyTemplates(ctx, plan)
		if syncErr == nil {
			_, err = db.ExecContext(ctx, `INSERT INTO core_geo_template_sync(project_id,version,total,changed) VALUES($1,$2,$3,$4)
   ON CONFLICT(project_id) DO UPDATE SET version=excluded.version,total=excluded.total,changed=excluded.changed`, project, res.Version, res.Templates.Total, res.Templates.Changed)
			if err != nil {
				syncErr = errStorage
			} else {
				res.Templates.Current = true
			}
		}
	}
	if clientSync && syncErr == nil {
		_, e := routing.clientAction(ctx, db, project, r.Host, clientRequest{Action: "sync", Version: res.Version, Link: pub.Key})
		if e != nil {
			syncErr = errors.Join(syncErr, e)
		}
	}
	res.Routing = routing.info(ctx, db, project, res.Happ, can)
	if pub != nil {
		latest, e := getPublication(ctx, db, project)
		if e != nil {
			syncErr = errors.Join(syncErr, e)
		} else if latest != nil {
			res.ClientAuto = latest.Options.Auto
			if canPublish(can) {
				res.Clients = latest.info(res.state)
			}
		}
	}
	if syncErr != nil {
		res.Routing.Failed = true
		res.Routing.Message = "Настройки сохранены. Выдача не подтверждена. " + syncErr.Error() + " Повторите сохранение для сверки."
	} else if res.Templates != nil && !res.Routing.Failed {
		res.Routing.Message = fmt.Sprintf("Default сохранён. Проверено шаблонов Xray — %d, обновлено — %d.", res.Templates.Total, res.Templates.Changed)
	} else if clientSync && !res.Routing.Failed {
		res.Routing.Message = "Direct сохранён. Профиль клиентов обновлён. Шаблоны Flow применяются отдельно."
	} else if syncNow && !res.Routing.Failed && res.Routing.Current {
		res.Routing.Message = "Remnawave подтвердил запись routing. Обновите тестовую подписку для проверки."
	}
	send(w, 200, res)
}
func (r *Release) matches(c change) bool {
	return r.Site.SHA256 == c.SiteHash && r.IP.SHA256 == c.IPHash
}
