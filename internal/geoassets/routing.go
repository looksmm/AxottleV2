package geoassets

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/looksmm/axottle/internal/secretstore"
)

// Routing always resolves credentials within the authenticated project.
type Routing struct {
	Secrets *secretstore.Service
	Resolve func(context.Context, string, string) (string, string, string, error)
}

type subscriptionRequest struct {
	Action     string `json:"action"`
	Connection string `json:"connection"`
	Version    int64  `json:"version"`
	Revision   string `json:"revision"`
	Link       string `json:"link"`
	Rule       string `json:"rule"`
	Create     bool   `json:"create"`
	Shared     bool   `json:"shared"`
	Auto       bool   `json:"auto"`
	Username   string `json:"username"`
	OS         string `json:"os"`
}

type routingInfo struct {
	Allowed     bool         `json:"allowed"`
	Connections []flowOption `json:"connections"`
	Connection  string       `json:"connection,omitempty"`
	Rule        string       `json:"rule,omitempty"`
	Link        string       `json:"link,omitempty"`
	Auto        bool         `json:"auto"`
	Created     bool         `json:"created"`
	Pending     bool         `json:"pending"`
	Current     bool         `json:"current"`
	Message     string       `json:"message,omitempty"`
	Failed      bool         `json:"failed,omitempty"`
}

type routingResponse struct {
	Project  string       `json:"project_id"`
	Info     *routingInfo `json:"routing"`
	Rules    []ruleChoice `json:"rules,omitempty"`
	Revision string       `json:"revision,omitempty"`
	Insert   int          `json:"insert,omitempty"`
	Global   bool         `json:"global,omitempty"`
	Drift    bool         `json:"drift,omitempty"`
	Probe    *probeResult `json:"probe,omitempty"`
}

// Store only the original target rule, never the entire settings document.
// The encrypted intent survives a disconnect between PATCH and readback.
type binding struct {
	Connection, Backend, Name, Applied, Value string
	Auto                                      bool
	Original                                  object
	Actor                                     string
	At                                        time.Time
}
type pending struct {
	Next          *binding
	Before, After string
}
type journal struct {
	Active *binding
	Intent *pending
}

func (j journal) target() *binding {
	if j.Active != nil {
		return j.Active
	}
	if j.Intent != nil {
		return j.Intent.Next
	}
	return nil
}
func (j journal) token() string {
	if j.target() == nil {
		return ""
	}
	return digest(j)
}

var (
	errStorage = errors.New("Не удалось прочитать или записать привязку в защищённом хранилище.")
	errUnknown = errors.New("Запись не подтверждена. Обновите правила для сверки с Remnawave. Повторная отправка приостановлена.")
	errDenied  = errors.New("Для выдачи нужны права geo_assets.manage, remnawave.manage и subscription_page.deploy.")
)

func canPublish(can func(string) bool) bool {
	return can("geo_assets.view") && can("geo_assets.manage") && can("remnawave.manage") && can("subscription_page.deploy")
}
func storeKey(project string) string { return "geo-happ:" + digest(project) }
func loadJournal(ctx context.Context, secrets *secretstore.Service, project string) (journal, error) {
	var j journal
	if secrets == nil {
		return j, nil
	}
	data, _, err := secrets.Get(ctx, storeKey(project))
	if errors.Is(err, secretstore.ErrNotFound) {
		return j, nil
	}
	if err != nil {
		return j, errStorage
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if dec.Decode(&j) != nil || j.target() == nil {
		return journal{}, errStorage
	}
	return j, nil
}
func (r *Routing) store(ctx context.Context, project string, j journal) error {
	var err error
	if j.target() == nil {
		err = r.Secrets.Delete(ctx, storeKey(project))
	} else {
		raw, e := json.Marshal(j)
		if e != nil {
			return errStorage
		}
		err = r.Secrets.Put(ctx, storeKey(project), "geo-happ-rule", raw, nil)
	}
	if err != nil {
		return errStorage
	}
	return nil
}

func (r *Routing) info(ctx context.Context, db *sql.DB, project, value string, can func(string) bool) *routingInfo {
	out := &routingInfo{Connections: []flowOption{}}
	if r == nil || r.Secrets == nil {
		return out
	}
	j, err := loadJournal(ctx, r.Secrets, project)
	if err != nil {
		out.Failed = true
		out.Message = err.Error()
		return out
	}
	out.Auto = j.Active != nil && j.Active.Auto
	out.Pending = j.Intent != nil
	if !canPublish(can) {
		return out
	}
	rows, err := db.QueryContext(ctx, "SELECT id,name FROM remnawave_connections WHERE project_id=$1 ORDER BY name,id", project)
	if err != nil {
		out.Failed = true
		out.Message = "Не удалось загрузить подключения Remnawave."
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var f flowOption
		if rows.Scan(&f.ID, &f.Name) != nil {
			out.Failed = true
			break
		}
		out.Connections = append(out.Connections, f)
	}
	if rows.Err() != nil || out.Failed {
		out.Failed = true
		out.Message = "Не удалось загрузить подключения Remnawave."
		return out
	}
	out.Allowed = true
	if b := j.target(); b != nil {
		out.Connection = b.Connection
		out.Rule = b.Name
		out.Link = j.token()
		out.Created = b.Original == nil
		out.Current = !out.Pending && b.Value == digest(value)
	}
	return out
}

func (r *Routing) remote(ctx context.Context, project, connection string) (remotePanel, error) {
	if connection == "" {
		return remotePanel{}, errors.New("Выберите подключение Remnawave.")
	}
	id, base, token, err := r.Resolve(ctx, project, connection)
	if err != nil || connection != id {
		return remotePanel{}, errors.New("Подключение Remnawave недоступно в проекте.")
	}
	return remotePanel{base: base, token: token}, nil
}

func matches(s *ruleset, b *binding, p remotePanel) bool {
	if b == nil {
		return true
	}
	i := s.find(b.Name)
	return digest([]string{p.base, s.id}) == b.Backend && i >= 0 && digest(s.rules[i]) == b.Applied
}

// Resolve an interrupted write only when one of the known documents is
// present. An unrelated third state must never cause a blind retry.
func (r *Routing) settle(ctx context.Context, project string, j *journal, s *ruleset) error {
	if j.Intent == nil {
		return nil
	}
	switch s.revision() {
	case j.Intent.After:
		j.Active = j.Intent.Next
	case j.Intent.Before:
	default:
		return errUnknown
	}
	j.Intent = nil
	return r.store(ctx, project, *j)
}

func (r *Routing) execute(ctx context.Context, db *sql.DB, project, actor string, in subscriptionRequest, automatic bool) (routingResponse, error) {
	result := routingResponse{Project: project}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	// A diagnostic request has no write side effects in Core. A slow public
	// endpoint should not delay edits or prevent another project's sync.
	if in.Action == "verify" {
		saved, err := read(ctx, db, project)
		if err != nil || saved.Release == nil || in.Version != saved.Version {
			return result, errChanged
		}
		j, err := loadJournal(ctx, r.Secrets, project)
		if err != nil {
			return result, err
		}
		if b := j.target(); in.Link != j.token() || b != nil && b.Connection != in.Connection {
			return result, errChanged
		}
		p, err := r.remote(ctx, project, in.Connection)
		if err != nil {
			return result, err
		}
		result.Probe, err = p.probe(ctx, in.Username, in.OS, saved.Policy.Happ(saved.Release), subscriptionHTTP)
		return result, err
	}
	// Serialize SRR replacements, including different projects pointing at
	// the same panel. A row lock also excludes a concurrent Direct save.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return result, errStorage
	}
	defer tx.Rollback()
	var locked bool
	if err = tx.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock(hashtext('axottle.geo.happ.srr'))").Scan(&locked); err != nil {
		return result, errStorage
	}
	if !locked {
		return result, errors.New("Идёт другая операция выдачи. Повторите через несколько секунд.")
	}
	var version int64
	if tx.QueryRowContext(ctx, "SELECT version FROM core_geo_direct WHERE project_id=$1 FOR UPDATE", project).Scan(&version) != nil || version != in.Version {
		return result, errChanged
	}
	saved, err := read(ctx, tx, project)
	if err != nil || saved.Release == nil {
		return result, errors.New("Сохраните GeoAssets перед настройкой выдачи.")
	}
	value := saved.Policy.Happ(saved.Release)
	j, err := loadJournal(ctx, r.Secrets, project)
	if err != nil {
		return result, err
	}
	b := j.target()
	if automatic {
		if j.Intent != nil {
			return result, errUnknown
		}
		if b == nil || !b.Auto || b.Value == digest(value) {
			return result, nil
		}
		in = subscriptionRequest{Action: "apply", Connection: b.Connection, Rule: b.Name, Auto: true, Shared: true}
	} else if in.Action != "inspect" && in.Link != j.token() {
		return result, errChanged
	}
	if in.Action == "forget" && b != nil {
		return result, r.store(ctx, project, journal{})
	}
	if in.Action == "pause" && j.Active != nil && j.Intent == nil {
		j.Active.Auto = false
		return result, r.store(ctx, project, j)
	}
	if b != nil && in.Connection != b.Connection {
		return result, errChanged
	}
	p, err := r.remote(ctx, project, in.Connection)
	if err != nil {
		return result, err
	}
	s, err := p.read(ctx)
	if err != nil {
		return result, err
	}
	if in.Action == "inspect" {
		if j.Intent != nil {
			if b.Backend != digest([]string{p.base, s.id}) {
				return result, errDrift
			}
			if err = r.settle(ctx, project, &j, s); err != nil {
				return result, err
			}
		}
		result.Revision = s.revision()
		result.Rules = s.choices(value)
		result.Global = s.globalRouting
		if s.find(happRuleName) == -1 {
			result.Insert = s.insertion() + 1
		}
		result.Drift = !matches(s, j.Active, p)
		return result, nil
	}
	if j.Intent != nil {
		return result, errUnknown
	}
	before := s.revision()
	if !automatic && before != in.Revision {
		return result, errChanged
	}
	if !matches(s, b, p) {
		return result, errDrift
	}
	var next *binding
	switch in.Action {
	case "apply":
		if len(value) > 7500 {
			return result, errors.New("Заголовок routing слишком большой для безопасной выдачи. Сократите список Direct.")
		}
		if b != nil && (in.Create || in.Rule != b.Name) {
			return result, errChanged
		}
		var original object
		if b != nil {
			original = b.Original
		} else if !in.Create {
			i := s.find(in.Rule)
			if i < 0 {
				return result, errChanged
			}
			original = s.rules[i].(object)
			// Mutate a separate object so that the encrypted backup stays intact.
			raw, _ := json.Marshal(original)
			var copy object
			d := json.NewDecoder(bytes.NewReader(raw))
			d.UseNumber()
			if d.Decode(&copy) != nil {
				return result, errInvalidRules
			}
			s.rules[i] = copy
		}
		rule, e := s.change(in.Rule, value, in.Create, in.Shared)
		if e != nil {
			return result, e
		}
		next = &binding{Connection: in.Connection, Backend: digest([]string{p.base, s.id}), Name: rule["name"].(string), Applied: digest(rule), Value: digest(value), Original: original, Auto: in.Auto, At: time.Now().UTC(), Actor: actor}
	case "rollback":
		if b == nil {
			return result, errChanged
		}
		i := s.find(b.Name)
		if b.Original == nil {
			s.config["rules"] = slices.Delete(s.rules, i, i+1)
		} else {
			s.rules[i] = b.Original
		}
	default:
		return result, errors.New("Неизвестная операция выдачи.")
	}
	after := s.revision()
	if before == after {
		return result, r.store(ctx, project, journal{Active: next})
	}
	latest, err := p.read(ctx)
	if err != nil {
		return result, err
	}
	if latest.revision() != before {
		return result, errChanged
	}
	j.Intent = &pending{Before: before, After: after, Next: next}
	if err = r.store(ctx, project, j); err != nil {
		return result, err
	}
	_, writeErr := p.request(ctx, "subscription-settings", object{"uuid": s.id, "responseRules": s.config})
	actual, err := p.read(ctx)
	if err != nil {
		return result, errUnknown
	}
	if e := r.settle(ctx, project, &j, actual); e != nil {
		return result, e
	}
	if actual.revision() != after {
		if writeErr != nil {
			return result, writeErr
		}
		return result, errors.New("Remnawave не подтвердил изменение. Обновите правила.")
	}
	return result, nil
}

func (r *Routing) serve(w http.ResponseWriter, req *http.Request, db *sql.DB, project, actor string, can func(string) bool) {
	if req.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	if !canPublish(can) {
		problem(w, 403, errDenied.Error())
		return
	}
	if r == nil || r.Secrets == nil || r.Resolve == nil {
		unavailable(w)
		return
	}
	var in subscriptionRequest
	if !decode(w, req, &in) {
		return
	}
	switch in.Action {
	case "inspect", "verify", "pause", "forget", "apply", "rollback":
	default:
		problem(w, 400, "Неизвестная операция выдачи.")
		return
	}
	res, err := r.execute(req.Context(), db, project, actor, in, false)
	if err != nil {
		problem(w, 409, err.Error())
		return
	}
	saved, err := read(req.Context(), db, project)
	if err != nil || saved.Release == nil {
		unavailable(w)
		return
	}
	res.Info = r.info(req.Context(), db, project, saved.Policy.Happ(saved.Release), can)
	send(w, 200, res)
}
