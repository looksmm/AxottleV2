package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/looksmm/AxottleV2/internal/franchise"
	"github.com/looksmm/AxottleV2/internal/remnapage"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

type probeConfig struct {
	Source   string `json:"source"`
	Revision string `json:"revision"`
}

// Only the encrypted store knows the username and stable account identity.
// Rotation of the revision invalidates both browser edits and cached samples.
// Nothing about the probe is part of the approval to repair or publish a page.
func probeKey(cfg subpage.Server, t deliveryTarget) string {
	return "delivery.probe.v1." + remnapage.Hash([]string{cfg.Project, cfg.Connection, t.Kind, t.ID})
}

func probeSecret(cfg subpage.Server, t deliveryTarget) string {
	return "subscription-probe:" + remnapage.Hash([]string{probeKey(cfg, t), t.Version, t.ProbeConfig.Revision})
}

type probeReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func loadProbeConfigs(ctx context.Context, db probeReader, cfg subpage.Server, targets []deliveryTarget) error {
	if cfg.CheckOnly || cfg.Project == "" {
		return nil
	}
	byKey := make(map[string]int, len(targets))
	keys := make([]string, 0, len(targets))
	for i := range targets {
		t := &targets[i]
		if t.Kind != "main" && t.Kind != "published" {
			continue
		}
		t.ProbeConfig = &probeConfig{Source: "none", Revision: remnapage.Hash([]string{"initial", t.Version})}
		if cfg.InventoryProbe(t.domain.Domain) != "" {
			t.ProbeConfig.Source = "file"
			continue
		}
		key := probeKey(cfg, *t)
		byKey[key] = i
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return nil
	}
	data, _ := json.Marshal(keys)
	rows, err := db.QueryContext(ctx, `SELECT key,value_json->>'version',value_json->>'revision',value_json->>'source'
 FROM system_settings WHERE key IN (SELECT jsonb_array_elements_text($1::jsonb))`, data)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key, version, revision, source string
		if err := rows.Scan(&key, &version, &revision, &source); err != nil {
			return err
		}
		if len(revision) != 64 || source != "panel" && source != "none" {
			return subpage.ErrInventory
		}
		t := &targets[byKey[key]]
		if version == t.Version {
			t.ProbeConfig = &probeConfig{Source: source, Revision: revision}
		}
	}
	return rows.Err()
}

func probeTarget(cfg subpage.Server, base string, d franchise.DeliveryDomain) deliveryTarget {
	t := deliveryTarget{Kind: "main", Domain: cfg.Domain, base: base}
	if d.ID != "" {
		t.Kind, t.ID, t.Domain, t.domain = "published", d.ID, d.Domain, d
	}
	t.Version = deliveryTargetVersion(cfg, t)
	return t
}

func currentProbe(ctx context.Context, db probeReader, cfg subpage.Server, base string, d franchise.DeliveryDomain) (deliveryTarget, error) {
	targets := []deliveryTarget{probeTarget(cfg, base, d)}
	err := loadProbeConfigs(ctx, db, cfg, targets)
	return targets[0], err
}

func (a *APIPlane) probeAccount(ctx context.Context, cfg subpage.Server, t deliveryTarget) (*subpage.ProbeAssignment, error) {
	if t.ProbeConfig == nil || t.ProbeConfig.Source != "panel" {
		return nil, nil
	}
	raw, _, err := a.Secrets.Get(ctx, probeSecret(cfg, t))
	if err != nil {
		return nil, err
	}
	var account subpage.ProbeAssignment
	if json.Unmarshal(raw, &account) != nil || !subpage.ValidProbeName(account.Username) || account.Identity == "" {
		return nil, subpage.ErrInventory
	}
	return &account, nil
}

type probeChange struct {
	Action    string `json:"action"`
	ID        string `json:"id"`
	Version   string `json:"version"`
	Revision  string `json:"revision"`
	Username  string `json:"username"`
	Dedicated bool   `json:"dedicated"`
}

func (p probeChange) matches(t deliveryTarget) bool {
	if t.ProbeConfig == nil || t.Version != p.Version || t.ProbeConfig.Revision != p.Revision {
		return false
	}
	return p.Action == "assign" && t.ProbeConfig.Source == "none" || p.Action == "clear" && t.ProbeConfig.Source == "panel"
}

func (a *APIPlane) editDeliveryProbe(w http.ResponseWriter, r *http.Request, op *Operator, cfg subpage.Server) {
	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	changed := func() {
		fail(409, "Настройки проверки изменились. Обновите список.")
	}
	var p probeChange
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF || len(p.Version) != 64 || len(p.Revision) != 64 ||
		!(p.Action == "assign" && p.Dedicated && subpage.ValidProbeName(p.Username) || p.Action == "clear" && !p.Dedicated && p.Username == "") {
		fail(400, "Проверьте параметры служебной подписки.")
		return
	}
	pid, cid := cfg.Project, cfg.Connection
	var domain franchise.DeliveryDomain
	if p.ID != "" {
		ds, err := a.franchises().DeliveryDomains(ctx, pid, cid, p.ID)
		if err != nil || len(ds) != 1 {
			changed()
			return
		}
		domain = ds[0]
	}
	var base, revision string
	var account subpage.ProbeAssignment
	if p.Action == "assign" {
		id, url, token, rev, err := a.remnaSnapshot(ctx, pid, cid)
		if err != nil || id != cid {
			storageFailure(w)
			return
		}
		base, revision = url, rev
		t, err := currentProbe(ctx, a.db, cfg, base, domain)
		if err != nil {
			storageFailure(w)
			return
		}
		if !p.matches(t) {
			changed()
			return
		}
		client := remnapage.Client{Base: base, Token: token}
		identity, err := client.IdentifyProbe(ctx, p.Username, domain.Squad, cfg.ProbeBase())
		if err != nil {
			if !errors.Is(err, remnapage.ErrInvalid) {
				fail(503, "Не удалось проверить служебную подписку в Remnawave.")
				return
			}
			fail(422, "Проверьте метку AXOTTLE_PROBE, группу, ссылку и лимит устройств.")
			return
		}
		account = subpage.ProbeAssignment{Username: p.Username, Identity: identity}
	} else {
		// Disabling a check must also work during a Remnawave outage.
		if err := a.db.QueryRowContext(ctx, `SELECT rtrim(trim(api_url),'/'),xmin::text FROM remnawave_connections WHERE project_id=$1 AND id=$2`, pid, cid).Scan(&base, &revision); err != nil {
			changed()
			return
		}
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	key := probeKey(cfg, probeTarget(cfg, base, domain))
	if _, err := lockDelivery(ctx, tx, key); err != nil {
		changed()
		return
	}
	actor, _, ok := a.authenticateOperator(r.WithContext(ctx), tx)
	if !ok || actor.ID != op.ID || !actor.IsBootstrapSuperuser || !actor.allowsResource(r, pid) {
		fail(403, "Доступ к проверке изменился.")
		return
	}
	fresh, err := subpage.LoadServer(pid, cid)
	if err != nil || fresh == nil || remnapage.Hash(fresh) != remnapage.Hash(cfg) {
		changed()
		return
	}
	var locked string
	if tx.QueryRowContext(ctx, `SELECT id FROM remnawave_connections WHERE project_id=$1 AND id=$2 AND xmin::text=$3 FOR SHARE NOWAIT`, pid, cid, revision).Scan(&locked) != nil {
		changed()
		return
	}
	if p.ID != "" && !franchise.LockDeliveryDomain(ctx, tx, pid, cid, domain, a.Secrets) {
		changed()
		return
	}
	t, err := currentProbe(ctx, tx, cfg, base, domain)
	if err != nil {
		storageFailure(w)
		return
	}
	if !p.matches(t) {
		changed()
		return
	}
	t.ProbeConfig = &probeConfig{Source: "none", Revision: randomHex(32)}
	if p.Action == "assign" {
		t.ProbeConfig.Source = "panel"
		payload, _ := json.Marshal(account)
		if err := a.Secrets.WithTx(tx).Put(ctx, probeSecret(cfg, t), "subscription_probe", payload, nil); err != nil {
			storageFailure(w)
			return
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO system_settings(key,value_json,updated_at)
 VALUES($1,jsonb_build_object('version',$2::text,'revision',$3::text,'source',$4::text),clock_timestamp())
 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=excluded.updated_at`, key, t.Version, t.ProbeConfig.Revision, t.ProbeConfig.Source)
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,status,metadata_json)
 VALUES('admin',$1,$2,'remnawave_connection',$3,'ok',jsonb_build_object('project_id',$4::text,'franchise',$5::text))`, actor.ID, "delivery.probe."+p.Action, cid, pid, p.ID)
	}
	if err != nil || tx.Commit() != nil {
		storageFailure(w)
		return
	}
	select {
	case a.delivery.wake <- struct{}{}:
	default:
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func sameProbe(a, b deliveryTarget) bool {
	if a.Version != b.Version {
		return false
	}
	if a.ProbeConfig == nil || b.ProbeConfig == nil {
		return a.ProbeConfig == b.ProbeConfig
	}
	return *a.ProbeConfig == *b.ProbeConfig
}

// Network calls run without database locks. Re-read the scoped inventory,
// publication and selection before using a link and accepting a sample.
func (a *APIPlane) probeCurrent(ctx context.Context, pid, cid, connectionRevision string, cfg subpage.Server, t deliveryTarget) bool {
	var revision string
	if a.db.QueryRowContext(ctx, "SELECT xmin::text FROM remnawave_connections WHERE project_id=$1 AND id=$2", pid, cid).Scan(&revision) != nil || revision != connectionRevision {
		return false
	}
	if t.ID != "" {
		domains, err := a.franchises().DeliveryDomains(ctx, pid, cid, t.ID)
		if err != nil || len(domains) != 1 || domains[0] != t.domain {
			return false
		}
	}
	fresh, err := subpage.LoadServer(pid, cid)
	if cfg.Project == "" {
		return err == nil && fresh == nil
	}
	if err != nil || fresh == nil || remnapage.Hash(fresh) != remnapage.Hash(cfg) {
		return false
	}
	after, err := currentProbe(ctx, a.db, *fresh, t.base, t.domain)
	return err == nil && sameProbe(t, after)
}
