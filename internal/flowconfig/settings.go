// Package flowconfig shares per-Flow delivery settings between the compiler and both HTTP routes.
package flowconfig

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	ConfiguratorModeInjectHosts       = "inject_hosts"
	ConfiguratorModeInjectHostsRelays = "inject_hosts_relays"
	ConfiguratorModeServerBalancer    = "server_balancer"
)

var validConfiguratorModes = []string{
	ConfiguratorModeInjectHosts,
	ConfiguratorModeInjectHostsRelays,
	ConfiguratorModeServerBalancer,
}

type configuratorModeOption struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Recommended bool   `json:"recommended,omitempty"`
}

func configuratorModeCatalog() []configuratorModeOption {
	return []configuratorModeOption{
		{
			ID:          ConfiguratorModeInjectHosts,
			Title:       "Прямые выходы и мосты",
			Description: "Клиент может подключаться напрямую или через входные ноды Flow. Приоритет определяют настройки балансировки.",
			Recommended: true,
		},
		{
			ID:          ConfiguratorModeInjectHostsRelays,
			Title:       "Только через входные ноды",
			Description: "Клиент выбирает доступный вход. Дальнейший путь задают связи и правила на схеме.",
		},
		{
			ID:          ConfiguratorModeServerBalancer,
			Title:       "Балансировка на сервере",
			Description: "Клиент подключается к входной ноде. Она выбирает выход по правилам Flow.",
		},
	}
}

// Empty Fingerprint preserves block-specific settings for existing flows.
type Settings struct {
	Relays      Relays `json:"tcp_relays,omitempty"`
	XHTTP       XHTTP  `json:"xhttp,omitzero"`
	Mode        string `json:"mode"`
	Fingerprint string `json:"fingerprint"`
	// The zero value enables the tested server policy for existing Flows and presets.
	DisableXHTTPPing bool `json:"disable_xhttp_ping"`
}

var fingerprints = []string{"chrome", "firefox", "safari", "ios", "edge", "android"}

var schema struct {
	sync.Mutex
	db *sql.DB
}

func Ensure(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("configurator unavailable")
	}
	schema.Lock()
	defer schema.Unlock()
	if schema.db == db {
		return nil
	}
	_, err := db.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS axottle_flow_configurator (
 bundle_id text PRIMARY KEY, mode text NOT NULL DEFAULT 'inject_hosts',
 fingerprint text NOT NULL DEFAULT '', updated_at timestamptz NOT NULL DEFAULT now());
 ALTER TABLE axottle_flow_configurator ADD COLUMN IF NOT EXISTS fingerprint text NOT NULL DEFAULT '';
 ALTER TABLE axottle_flow_configurator ADD COLUMN IF NOT EXISTS disable_xhttp_ping boolean NOT NULL DEFAULT false;
 CREATE TABLE IF NOT EXISTS axottle_flow_presets (
 project_id text NOT NULL, name text NOT NULL, mode text NOT NULL, fingerprint text NOT NULL,
 balancer_settings jsonb NOT NULL, PRIMARY KEY(project_id,name));
 ALTER TABLE axottle_flow_presets ADD COLUMN IF NOT EXISTS disable_xhttp_ping boolean NOT NULL DEFAULT false;
 ALTER TABLE axottle_flow_configurator ADD COLUMN IF NOT EXISTS tcp_relays text NOT NULL DEFAULT '';
 ALTER TABLE axottle_flow_configurator ADD COLUMN IF NOT EXISTS xhttp jsonb NOT NULL DEFAULT '{}';
 ALTER TABLE axottle_flow_presets ADD COLUMN IF NOT EXISTS xhttp jsonb NOT NULL DEFAULT '{}'`)
	if err == nil {
		schema.db = db
	}
	return err
}

func Load(ctx context.Context, db *sql.DB, flow string) (Settings, time.Time, error) {
	var cfg Settings
	var at time.Time
	if err := Ensure(ctx, db); err != nil {
		return cfg, at, err
	}
	err := db.QueryRowContext(ctx, `SELECT mode,fingerprint,disable_xhttp_ping,xhttp,tcp_relays,updated_at FROM axottle_flow_configurator WHERE bundle_id=$1`, flow).Scan(&cfg.Mode, &cfg.Fingerprint, &cfg.DisableXHTTPPing, &cfg.XHTTP, &cfg.Relays, &at)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if !slices.Contains(validConfiguratorModes, cfg.Mode) {
		cfg.Mode = ConfiguratorModeInjectHosts
	}
	if cfg.Fingerprint != "" && !slices.Contains(fingerprints, cfg.Fingerprint) {
		return cfg, at, errors.New("invalid configured fingerprint")
	}
	return cfg, at, err
}

var errInvalid = errors.New("Проверьте режим, fingerprint и диапазоны XHTTP. Выберите один лимит XMUX.")

var errFlowChanged = errors.New("Параметры Flow изменились в другом окне. Обновите схему перед сохранением.")

// Keep the version of this write, never a later editor's revision. Older API
// clients omit the precondition. All mutations share the same parent lock.
type flowRevision struct {
	expected *time.Time
	updated  time.Time
	balancer json.RawMessage
}

func (v *flowRevision) lock(ctx context.Context, tx *sql.Tx, project, flow string) error {
	if err := tx.QueryRowContext(ctx, `SELECT updated_at, coalesce(balancer_settings_json,'{}'::jsonb)
 FROM connection_bundles WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, flow).Scan(&v.updated, &v.balancer); err != nil {
		return err
	}
	if v.expected != nil && !v.expected.Equal(v.updated) {
		return errFlowChanged
	}
	return nil
}

func (v *flowRevision) commit(ctx context.Context, tx *sql.Tx, flow string) error {
	if err := tx.QueryRowContext(ctx, `SELECT updated_at,coalesce(balancer_settings_json,'{}'::jsonb) FROM connection_bundles WHERE id=$1`, flow).Scan(&v.updated, &v.balancer); err != nil {
		return err
	}
	return tx.Commit()
}

// Omitted fields keep their current values, including for older mode-only clients.
// Setting fingerprint to the empty string explicitly restores per-block defaults.
func Save(ctx context.Context, db *sql.DB, project, flow string, mode, fp *string) (Settings, time.Time, error) {
	return save(ctx, db, project, flow, mode, fp, nil, nil, &flowRevision{})
}

func save(ctx context.Context, db *sql.DB, project, flow string, mode, fp *string, disabled *bool, transport *XHTTP, rev *flowRevision) (Settings, time.Time, error) {
	var cfg Settings
	var at time.Time
	if mode == nil && fp == nil && disabled == nil && transport == nil {
		return cfg, at, errInvalid
	}
	if mode != nil {
		m := strings.ToLower(strings.TrimSpace(*mode))
		if !slices.Contains(validConfiguratorModes, m) {
			return cfg, at, errInvalid
		}
		mode = &m
	}
	if fp != nil {
		f := strings.ToLower(strings.TrimSpace(*fp))
		if f != "" && !slices.Contains(fingerprints, f) {
			return cfg, at, errInvalid
		}
		fp = &f
	}
	if err := Ensure(ctx, db); err != nil {
		return cfg, at, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return cfg, at, err
	}
	defer tx.Rollback()
	if err = rev.lock(ctx, tx, project, flow); err != nil {
		return cfg, at, err
	}
	cfg, at, err = saveLocked(ctx, tx, flow, mode, fp, disabled, transport, nil)
	if err != nil {
		return cfg, at, err
	}
	return cfg, at, rev.commit(ctx, tx, flow)
}

// SaveXHTTPLocked shares the configurator write with a Flow settings PATCH.
// The caller has already checked the revision and locked the parent bundle.
func SaveXHTTPLocked(ctx context.Context, tx *sql.Tx, flow string, transport XHTTP) error {
	_, _, err := saveLocked(ctx, tx, flow, nil, nil, nil, &transport, nil)
	return err
}

// The caller holds the bundle row lock. Mark a previously applied Flow dirty
// only when delivery settings actually change. A preset and a field edit use
// the same write path, with no intermediate state visible to compilation.
func saveLocked(ctx context.Context, tx *sql.Tx, flow string, mode, fp *string, disabled *bool, transport *XHTTP, balancer json.RawMessage) (Settings, time.Time, error) {
	var before Settings
	err := tx.QueryRowContext(ctx, `SELECT mode,fingerprint,disable_xhttp_ping,xhttp,tcp_relays FROM axottle_flow_configurator WHERE bundle_id=$1`, flow).Scan(&before.Mode, &before.Fingerprint, &before.DisableXHTTPPing, &before.XHTTP, &before.Relays)
	if errors.Is(err, sql.ErrNoRows) {
		before.Mode = ConfiguratorModeInjectHosts
	} else if err != nil {
		return Settings{}, time.Time{}, err
	}
	cfg := before
	if transport != nil {
		if !transport.Valid() {
			return Settings{}, time.Time{}, errInvalid
		}
		cfg.XHTTP = *transport
	}
	if disabled != nil {
		cfg.DisableXHTTPPing = *disabled
	}
	if mode != nil {
		cfg.Mode = *mode
	}
	if fp != nil {
		cfg.Fingerprint = *fp
	}
	var at time.Time
	err = tx.QueryRowContext(ctx, `INSERT INTO axottle_flow_configurator(bundle_id,mode,fingerprint,disable_xhttp_ping,xhttp)
 VALUES($1,$2,$3,$4,$5::jsonb) ON CONFLICT(bundle_id) DO UPDATE SET mode=excluded.mode,
 fingerprint=excluded.fingerprint,disable_xhttp_ping=excluded.disable_xhttp_ping,xhttp=excluded.xhttp,updated_at=now() RETURNING updated_at`, flow, cfg.Mode, cfg.Fingerprint, cfg.DisableXHTTPPing, cfg.XHTTP.raw()).Scan(&at)
	if err != nil {
		return cfg, at, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE connection_bundles SET
 balancer_settings_json=coalesce($2::jsonb,balancer_settings_json),
 status=CASE WHEN status='applied' THEN 'ready_to_apply' ELSE status END,
 work_state=CASE WHEN work_state='applied' THEN 'dirty' ELSE work_state END, updated_at=greatest(clock_timestamp(),updated_at+interval '1 microsecond')
 WHERE id=$1 AND ($3 OR ($2::jsonb IS NOT NULL AND balancer_settings_json IS DISTINCT FROM $2::jsonb))`, flow, []byte(balancer), cfg != before)
	return cfg, at, err
}

// Serve is called only after checking method, operator and Flow access.
func Serve(w http.ResponseWriter, r *http.Request, db *sql.DB, project, flow string, canEdit bool) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	var cfg Settings
	var at time.Time
	var err error
	var rev flowRevision
	if r.Method == http.MethodGet {
		cfg, at, err = Load(r.Context(), db, flow)
	} else {
		var body struct {
			Expected         *time.Time      `json:"expected_flow_updated_at"`
			Edit             json.RawMessage `json:"relay_edit"`
			Relays           json.RawMessage `json:"tcp_relays"`
			Mode             *string         `json:"mode"`
			Fingerprint      *string         `json:"fingerprint"`
			DisableXHTTPPing *bool           `json:"disable_xhttp_ping"`
			XHTTP            *XHTTP          `json:"xhttp"`
			Preset           *presetRequest  `json:"preset"`
		}
		raw, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<10))
		bodyErr := json.Unmarshal(raw, &body)
		rev.expected = body.Expected
		if !canEdit {
			err = errPresetDenied
		} else if readErr != nil || bodyErr != nil {
			err = errInvalid
		} else if body.Edit != nil || body.Relays != nil {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": "flow.relay_graph_required", "error": "Настройте ретранслятор на схеме Flow. Обновите редактор."})
			return
		} else if body.Preset != nil {
			if body.Mode != nil || body.Fingerprint != nil || body.DisableXHTTPPing != nil || body.XHTTP != nil {
				err = errPresetInvalid
			} else if err = changePreset(r.Context(), db, project, flow, *body.Preset, &rev); err == nil {
				cfg, at, err = Load(r.Context(), db, flow)
			}
		} else {
			cfg, at, err = save(r.Context(), db, project, flow, body.Mode, body.Fingerprint, body.DisableXHTTPPing, body.XHTTP, &rev)
		}
	}
	var presets []preset
	var bal json.RawMessage
	if err == nil && canEdit {
		presets, err = listPresets(r.Context(), db, project)
		if err == nil && !rev.updated.IsZero() {
			bal = rev.balancer
		} else if err == nil {
			err = db.QueryRowContext(r.Context(), `SELECT coalesce(balancer_settings_json,'{}'::jsonb) FROM connection_bundles WHERE project_id=$1 AND id=$2`, project, flow).Scan(&bal)
		}
	}
	if err != nil {
		status, msg := http.StatusServiceUnavailable, "Настройки конфигуратора недоступны."
		switch err {
		case errInvalid, errPresetInvalid:
			status, msg = http.StatusBadRequest, err.Error()
		case errPresetDenied:
			status, msg = http.StatusForbidden, err.Error()
		case errPresetMissing:
			status, msg = http.StatusNotFound, err.Error()
		case errFlowChanged:
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": "flow.changed", "error": err.Error()})
			return
		case errPresetExists:
			status, msg = http.StatusConflict, err.Error()
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
		return
	}
	result := map[string]any{"can_edit": canEdit, "flow_id": flow, "mode": cfg.Mode, "fingerprint": cfg.Fingerprint, "disable_xhttp_ping": cfg.DisableXHTTPPing, "xhttp": cfg.XHTTP, "fingerprints": fingerprints, "modes": configuratorModeCatalog()}
	if canEdit {
		if !rev.updated.IsZero() {
			result["flow_updated_at"] = rev.updated
		}
		result["presets"] = presets
		result["recommended"] = recommended
		result["balancer_settings"] = bal
	}
	if service := systemStatus(r.Context(), db, project, flow); service != nil {
		result["transit_service"] = service
	}
	if !at.IsZero() {
		result["updated_at"] = at.UTC().Format(time.RFC3339Nano)
	}
	_ = json.NewEncoder(w).Encode(result)
}
