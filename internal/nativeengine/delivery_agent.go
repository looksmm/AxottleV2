package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2/internal/franchise"
	"github.com/looksmm/AxottleV2/internal/remnapage"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

const deliveryPeriod = 5 * time.Minute
const deliveryTTL = 11 * time.Minute

// All addresses come from the local inventory or the saved franchise.
// A panel probe needs a separate owner assignment for a marked service account.
type deliveryWorker struct {
	pool       poolObservations
	partnerDNS func([]franchise.Record) franchise.DNSInfo
	mu         sync.Mutex
	samples    map[string]deliverySample
	wake       chan struct{}
}

type deliverySample struct {
	Checked    int64               `json:"checked"`
	Inspection *subpage.Inspection `json:"inspection,omitempty"`
	Link       string              `json:"link,omitempty"`
	DNS        bool                `json:"dns,omitempty"`
}

type deliveryTarget struct {
	EdgePlacement  string          `json:"edge_placement,omitempty"`
	ProbeConfig    *probeConfig    `json:"probe_config,omitempty"`
	CanSchedule    bool            `json:"can_schedule,omitempty"`
	Scheduled      bool            `json:"scheduled,omitempty"`
	Preparing      bool            `json:"preparing,omitempty"`
	ScheduleFailed bool            `json:"schedule_failed,omitempty"`
	Kind           string          `json:"kind"`
	ID             string          `json:"id"`
	Domain         string          `json:"domain"`
	Version        string          `json:"version"`
	Auto           bool            `json:"auto,omitempty"`
	Managed        bool            `json:"managed,omitempty"`
	IP             string          `json:"ip,omitempty"`
	TXT            string          `json:"txt,omitempty"`
	Bound          bool            `json:"bound,omitempty"`
	Sample         *deliverySample `json:"sample,omitempty"`
	key            string
	domain         franchise.DeliveryDomain
	revision       int64
	base           string
}

func (a *APIPlane) deliveryTargets(ctx context.Context, cfg subpage.Server) ([]deliveryTarget, error) {
	pid, cid := cfg.Project, cfg.Connection
	var base, connectionRevision string
	if err := a.db.QueryRowContext(ctx, "SELECT api_url,xmin::text FROM remnawave_connections WHERE project_id=$1 AND id=$2", pid, cid).Scan(&base, &connectionRevision); err != nil {
		return nil, err
	}
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	s := a.franchises()
	live, err := s.DeliveryDomains(ctx, pid, cid, "")
	if err != nil {
		return nil, err
	}
	records, err := s.List(ctx, pid)
	if err != nil {
		return nil, err
	}
	edge := a.deliveryDNS(ctx, a.db, records)
	rows := []deliveryTarget{{Kind: "main", Domain: cfg.Domain}}
	for _, d := range live {
		rows = append(rows, deliveryTarget{Kind: "published", ID: d.ID, Domain: d.Domain, Managed: d.Page != "" && !cfg.CheckOnly, domain: d})
	}
	for _, r := range records {
		if r.Deleting || r.Published != 0 || !r.Draft.PartnerDomain || r.Draft.Connection != cid || r.Draft.Domain == "" {
			continue
		}
		rows = append(rows, deliveryTarget{Kind: "draft", ID: r.ID, Domain: r.Draft.Domain, revision: r.Revision, IP: edge.Target(r.ID), TXT: edge.TXT[r.ID], Bound: r.Bound, Managed: !cfg.CheckOnly && edge.TXT[r.ID] != ""})
	}
	// Include private fields explicitly. DeliveryDomain hides UUIDs from JSON.

	inventory := remnapage.Hash(cfg)
	for i := range rows {
		t := &rows[i]
		if t.Kind == "published" && t.domain.UsesGateway() || t.Kind == "draft" {
			// Compare configured destinations, not DNS reachability or TLS.
			// Do not expose the private inventory or edge key to the browser.
			t.EdgePlacement = "unknown"
			gateway := t.IP
			if t.Kind == "published" {
				gateway = t.domain.GatewayIP
			}
			if gateway != "" && cfg.Target != "" && !cfg.CheckOnly {
				t.EdgePlacement = "separate"
				if gateway == cfg.Target {
					t.EdgePlacement = "shared"
				}
			}
		}
		t.CanSchedule = t.Kind == "draft" && t.Managed && !t.Bound && t.IP != ""
		t.base = base
		t.Version = deliveryTargetVersion(cfg, *t)
	}
	if err := loadProbeConfigs(ctx, a.db, cfg, rows); err != nil {
		return nil, err
	}
	for i := range rows {
		t := &rows[i]
		t.key = remnapage.Hash([]any{t.Version, inventory, t.ProbeConfig, connectionRevision, edge.IP})
	}
	return rows, nil
}

func (a *APIPlane) deliveryDNS(ctx context.Context, q probeReader, records []franchise.Record) franchise.DNSInfo {
	if a.delivery.partnerDNS != nil {
		return a.delivery.partnerDNS(records)
	}
	return franchise.PartnerDNS(ctx, q, records, a.Secrets)
}

func deliveryTargetVersion(cfg subpage.Server, t deliveryTarget) string {
	scope := remnapage.Hash([]any{cfg.Project, cfg.Connection, t.base, cfg.Domain, cfg.Prefix, cfg.CheckOnly})
	d := t.domain
	version := remnapage.Hash([]any{scope, t.Kind, t.ID, t.Domain, t.revision, d.Squad, d.Page, d.Partner, d.Published, d.GatewayIP, t.IP, t.TXT})
	if t.Kind == "draft" {
		return remnapage.Hash([]string{version, deliveryInventory(&cfg)})
	}
	return version
}

func (w *deliveryWorker) attach(rows []deliveryTarget, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range rows {
		s, ok := w.samples[rows[i].key]
		if ok && s.Checked > 0 && s.Checked <= now.Unix() && now.Sub(time.Unix(s.Checked, 0)) < deliveryTTL {
			rows[i].Sample = &s
		}
	}
}

func (a *APIPlane) StartDeliveryAgent(ctx context.Context) {
	if a.Secrets == nil {
		return
	}
	a.delivery.wake = make(chan struct{}, 1)
	go func() {
		tick := time.NewTicker(deliveryPeriod)
		defer tick.Stop()
		for {
			cfg, err := subpage.ConfiguredServer()
			if err == nil && cfg != nil && !a.FranchisesUnavailable() {
				a.delivery.pool.checkMain(ctx, cfg, net.DefaultResolver, poolCertificate)
				a.checkDelivery(ctx, *cfg)
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			case <-a.delivery.wake:
			}
		}
	}()
}

func (a *APIPlane) checkDelivery(ctx context.Context, cfg subpage.Server) {
	targets, err := a.deliveryTargets(ctx, cfg)
	if err != nil {
		return
	}
	w := &a.delivery
	keys := make(map[string]bool, len(targets))
	for _, t := range targets {
		keys[t.key] = true
	}
	w.mu.Lock()
	if w.samples == nil {
		w.samples = map[string]deliverySample{}
	}
	for key := range w.samples {
		if !keys[key] {
			delete(w.samples, key)
		}
	}
	w.mu.Unlock()
	// Limit the number of simultaneous network requests even on large installations.
	var wg sync.WaitGroup
	sem := make(chan struct{}, 3)
	defer wg.Wait()
	for _, t := range targets {
		select {
		case <-ctx.Done():
			return
		case sem <- struct{}{}:
		}
		wg.Go(func() {
			defer func() { <-sem }()
			child, cancel := context.WithTimeout(ctx, 55*time.Second)
			defer cancel()
			s := a.deliveryProbe(child, cfg, t)
			if child.Err() != nil || s.Checked == 0 {
				return
			}
			w.mu.Lock()
			w.samples[t.key] = s
			w.mu.Unlock()
		})
	}
}

func (a *APIPlane) deliveryProbe(ctx context.Context, cfg subpage.Server, t deliveryTarget) deliverySample {
	if t.Kind == "draft" {
		ok := t.TXT != "" && franchise.PartnerDNSReady(ctx, a.db, cfg.Project, cfg.Connection, t.ID, t.Domain, a.Secrets)
		if ok && t.CanSchedule {
			a.prepareWhenReady(ctx, cfg, t)
		}
		return deliverySample{Checked: time.Now().Unix(), DNS: ok}
	}
	pid, cid := cfg.Project, cfg.Connection
	found, base, token, revision, err := a.remnaSnapshot(ctx, pid, cid)
	if err != nil || found != cid || base != t.base {
		return deliverySample{}
	}
	stillCurrent := func() bool { return a.probeCurrent(ctx, pid, cid, revision, cfg, t) }
	if !stillCurrent() {
		return deliverySample{}
	}
	reading := deliverySample{}
	d := t.domain
	var gateway *bool
	if t.Kind == "published" {
		if d.Page != "" {
			reading.Link = a.deliveryLink(ctx, cfg, t)
		}
		ok := a.franchises().CheckGateway(ctx, d)
		gateway = &ok
	}
	assigned, err := a.probeAccount(ctx, cfg, t)
	if err != nil {
		return deliverySample{}
	}
	report := cfg.InspectWithProbe(ctx, remnapage.Client{Base: base, Token: token}, d.Domain, d.Squad, d.Page, gateway, true, assigned, stillCurrent)
	if !stillCurrent() {
		return deliverySample{}
	}
	reading.Checked, reading.Inspection = report.Checked, &report
	return reading
}

func policyKey(pid, cid, id string) string {
	return "delivery.auto.v1." + remnapage.Hash([]string{pid, cid, id})
}

// The same lock gates policy changes on every Core instance. The journal
// associates consent with one publication and an exact Remnawave destination.
func lockDelivery(ctx context.Context, tx *sql.Tx, key string) (string, error) {
	var ok bool
	if err := tx.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))", key).Scan(&ok); err != nil || !ok {
		return "", franchise.ErrConflict
	}
	var version string
	err := tx.QueryRowContext(ctx, "SELECT coalesce(value_json->>'version','') FROM system_settings WHERE key=$1", key).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return version, err
}

func (a *APIPlane) deliveryLink(ctx context.Context, cfg subpage.Server, t deliveryTarget) string {
	pid, cid := cfg.Project, cfg.Connection
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return "unavailable"
	}
	defer tx.Rollback()
	version, err := lockDelivery(ctx, tx, policyKey(pid, cid, t.ID))
	if err != nil {
		return "unavailable"
	}
	apply := version == t.Version && t.Version != "" && !cfg.CheckOnly
	if !apply {
		tx.Rollback()
	}
	state, _ := a.franchises().ReconcileDeliveryPage(ctx, pid, cid, t.domain, t.base, apply)
	if apply && (state == "restored" || state == "unavailable") {
		status := "ok"
		if state != "restored" {
			status = "error"
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,status,metadata_json)
 VALUES ('system','delivery-agent','delivery.reconcile','franchise',$1,$2,jsonb_build_object('project_id',$3::text,'result',$4::text))`, t.ID, status, pid, state)
		if err != nil || tx.Commit() != nil {
			return "unavailable"
		}
	}
	return state
}

// A domain can appear under a different role after publication. Only an
// unfiltered legacy request may read the entire connection.
type deliveryAgentScope struct{ domain, kind string }

func readDeliveryAgentScope(r *http.Request) (deliveryAgentScope, bool) {
	// ParseForm reports malformed escapes instead of silently dropping a
	// selector. Delivery actions are JSON, so the body remains untouched.
	if r.ParseForm() != nil {
		return deliveryAgentScope{}, false
	}
	q := r.Form
	if !q.Has("domain") && !q.Has("kind") {
		return deliveryAgentScope{}, true
	}
	s := deliveryAgentScope{q.Get("domain"), q.Get("kind")}
	return s, len(q["domain"]) == 1 && len(q["kind"]) == 1 && subpage.ValidServerDomain(s.domain) &&
		(s.kind == "main" || s.kind == "published" || s.kind == "draft")
}

func (s deliveryAgentScope) selectTargets(all []deliveryTarget) ([]deliveryTarget, bool) {
	if s.domain == "" {
		return all, true
	}
	selected := []deliveryTarget{}
	for _, target := range all {
		if target.Domain == s.domain && target.Kind == s.kind {
			if len(selected) != 0 {
				return nil, false
			}
			selected = append(selected, target)
		}
	}
	return selected, true
}

func (a *APIPlane) deliveryControl(w http.ResponseWriter, r *http.Request, op *Operator, cfg subpage.Server) {
	ctx := r.Context()
	pid, cid := cfg.Project, cfg.Connection
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	scope, valid := readDeliveryAgentScope(r)
	if !valid {
		fail(400, "Укажите домен и его роль.")
		return
	}
	var change struct{ Action, ID, Version string }
	if r.Method == "POST" {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&change) != nil || dec.Decode(new(any)) != io.EOF || change.ID == "" || len(change.Version) != 64 ||
			(change.Action != "enable" && change.Action != "disable" && change.Action != "prepare" && change.Action != "schedule" && change.Action != "cancel") {
			fail(400, "Проверьте действие и версию домена.")
			return
		}
		if cfg.CheckOnly {
			fail(403, "Доступна только проверка выдачи.")
			return
		}
	}
	targets, err := a.deliveryTargets(ctx, cfg)
	if err != nil {
		storageFailure(w)
		return
	}
	targets, unique := scope.selectTargets(targets)
	if !unique {
		fail(409, "Назначение домена неоднозначно. Обновите список.")
		return
	}
	if r.Method == "GET" {
		keys := []string{}
		for _, t := range targets {
			if t.Managed && (t.Kind == "published" || t.CanSchedule) {
				keys = append(keys, policyKey(pid, cid, t.ID))
			}
		}
		if len(keys) > 0 {
			data, _ := json.Marshal(keys)
			rows, err := a.db.QueryContext(ctx, `SELECT key,value_json->>'version',`+preparationStateSQL+` FROM system_settings WHERE key IN (SELECT jsonb_array_elements_text($1::jsonb))`, data)
			if err != nil {
				storageFailure(w)
				return
			}
			defer rows.Close()
			versions, states := map[string]string{}, map[string]string{}
			for rows.Next() {
				var key, version, state string
				if rows.Scan(&key, &version, &state) != nil {
					storageFailure(w)
					return
				}
				versions[key], states[key] = version, state
			}
			if rows.Err() != nil {
				storageFailure(w)
				return
			}
			for i, t := range targets {
				key := policyKey(pid, cid, t.ID)
				if versions[key] != t.Version {
					continue
				}
				targets[i].Auto = t.Managed && t.Kind == "published"
				targets[i].Scheduled = t.CanSchedule && states[key] == "waiting"
				targets[i].Preparing = t.CanSchedule && states[key] == "started"
				targets[i].ScheduleFailed = t.CanSchedule && states[key] == "failed"
			}
		}
		a.delivery.attach(targets, time.Now())
		writeJSON(w, 200, map[string]any{"project_id": pid, "connection_id": cid, "targets": targets, "period": int(deliveryPeriod.Seconds()), "ttl": int(deliveryTTL.Seconds())})
		return
	}
	var target deliveryTarget
	for _, t := range targets {
		if t.ID == change.ID && t.Version == change.Version && t.Managed {
			target = t
			break
		}
	}
	schedule := change.Action == "schedule" || change.Action == "cancel"
	if target.ID == "" || (change.Action == "prepare" || schedule) != (target.Kind == "draft") || schedule && !target.CanSchedule {
		fail(409, "Подключение или домен изменились. Обновите список.")
		return
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	key := policyKey(pid, cid, target.ID)
	version, err := lockDelivery(ctx, tx, key)
	if err != nil {
		fail(409, "Агент уже работает с доменом. Повторите позже.")
		return
	}
	current, _, ok := a.authenticateOperator(r, tx)
	if !ok || current.ID != op.ID || !current.IsBootstrapSuperuser || !current.allowsResource(r, pid) {
		fail(403, "Доступ к управлению изменился.")
		return
	}
	if schedule {
		err := changePreparation(ctx, tx, cfg, target, change.Action, current)
		if errors.Is(err, subpage.ErrChanged) {
			fail(409, "Состояние черновика изменилось. Обновите список.")
			return
		}
		if err != nil {
			storageFailure(w)
			return
		}
	} else if change.Action == "prepare" {
		state, err := preparationState(ctx, tx, key, target.Version)
		if err != nil {
			storageFailure(w)
			return
		}
		if state == "waiting" || state == "started" {
			fail(409, "Автоматическая подготовка уже назначена.")
			return
		}
		if !franchise.PartnerDNSReady(ctx, tx, cfg.Project, cfg.Connection, target.ID, target.Domain, a.Secrets) {
			fail(409, "Проверьте A и TXT партнёра. Дождитесь обновления DNS.")
			return
		}
		child, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		err = a.prepareDelivery(child, tx, cfg, &target, op.ID)
		a.recordAudit(ctx, op, "delivery.prepare", "franchise", target.ID, target.Domain, "Подготовка домена партнёра", err == nil)
		if err != nil {
			fail(409, "Домен ещё не готов. Обновите состояние и проверьте настройки франшизы перед повтором.")
			return
		}
	} else {
		// A publish or a change of destination may have completed while
		// the request was waiting for ownership and session checks.
		var currentID string
		err = tx.QueryRowContext(ctx, `SELECT s.id FROM franchise_services s
 JOIN remnawave_connections c ON c.project_id=s.project_id AND c.id=$2
 JOIN franchise_setup f ON f.service=s.id AND f.connection=c.id AND f.squad=$5 AND f.page=$6
 WHERE s.project_id=$1 AND s.id=$3 AND s.published::text=$4 AND s.deletion IS NULL
 AND s.live->>'Connection'=c.id AND s.live->>'External'=$5 AND s.live->>'Domain'=$7
 AND rtrim(trim(c.api_url),'/')=$8 FOR SHARE OF s,c,f NOWAIT`,
			pid, cid, target.ID, target.domain.Published, target.domain.Squad, target.domain.Page, target.Domain, target.base).Scan(&currentID)
		if err != nil {
			fail(409, "Публикация изменяется. Обновите список.")
			return
		}
		enable := change.Action == "enable"
		if enable == (version == target.Version) {
			fail(409, "Режим уже изменён. Обновите список.")
			return
		}
		next := ""
		if enable {
			next = target.Version
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO system_settings(key,value_json,updated_at)
 VALUES($1,jsonb_build_object('version',$2::text),clock_timestamp()) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=excluded.updated_at`, key, next)
		if err == nil {
			_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,status,metadata_json)
 VALUES ('admin',$1,$2,'franchise',$3,'ok',jsonb_build_object('project_id',$4::text))`, op.ID, "delivery."+change.Action, target.ID, pid)
		}
		if err != nil {
			storageFailure(w)
			return
		}
	}
	if tx.Commit() != nil {
		storageFailure(w)
		return
	}
	select {
	case a.delivery.wake <- struct{}{}:
	default:
	}
	writeJSON(w, 200, map[string]any{"project_id": pid, "connection_id": cid, "action": change.Action, "id": target.ID})
}

// Only a never-published draft is eligible. Change repeats validation under
// its own optimistic revision check. Neither step publishes or contacts a bot.
func (a *APIPlane) prepareDelivery(ctx context.Context, tx *sql.Tx, cfg subpage.Server, t *deliveryTarget, actor string) error {
	s := a.franchises()
	var blank bool
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(s.draft->>'External','')='' FROM franchise_services s
 JOIN remnawave_connections c ON c.project_id=s.project_id AND c.id=$4
 WHERE s.project_id=$1 AND s.id=$2 AND s.revision=$3 AND s.published IS NULL AND s.deletion IS NULL
 AND s.draft->>'Connection'=c.id AND s.draft->>'Domain'=$5 AND s.draft @> '{"PartnerDomain":true}'
 AND rtrim(trim(c.api_url),'/')=$6 FOR SHARE OF c NOWAIT`, cfg.Project, t.ID, t.revision, cfg.Connection, t.Domain, t.base).Scan(&blank); err != nil {
		return err
	}
	in := franchise.Change{Project: cfg.Project, ID: t.ID, Revision: t.revision}
	if blank {
		row, err := s.Change(ctx, cfg.Project, actor, "provision", in)
		if err != nil {
			return err
		}
		in.Revision = row.Revision
		t.revision = row.Revision
	}
	if !a.matchesDeliveryDNS(ctx, tx, cfg, *t) {
		return subpage.ErrChanged
	}
	in.SkipBound = true
	_, err := s.Change(ctx, cfg.Project, actor, "bind", in)
	return err
}
