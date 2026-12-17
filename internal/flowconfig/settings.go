// Package flowconfig shares per-Flow delivery settings between the compiler and both HTTP routes.
package flowconfig

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/looksmm/axottle/internal/tcprelay"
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
			Title:       "injectHosts · Прямые выходы + RU-мосты",
			Description: "Открытый мульти-серверный конфиг: прямые EU-выходы (в протоколе входа Flow, например XHTTP+REALITY) + RU-мосты в резерве, клиентский балансер, DoH DNS и прямой РФ-трафик.",
			Recommended: true,
		},
		{
			ID:          ConfiguratorModeInjectHostsRelays,
			Title:       "injectHosts · Только RU-мосты",
			Description: "Открытый мульти-серверный конфиг каскадов через РФ: каждый EU- и AI-выход получает свой vlessRouteId через входные RU-ноды (без прямых EU-подключений), клиент сам выбирает лучший каскад и направляет нейросети в AI-пул.",
		},
		{
			ID:          ConfiguratorModeServerBalancer,
			Title:       "Серверный балансер (RU-5 / burstObservatory)",
			Description: "Лёгкий клиентский конфиг с 1 точкой входа (proxy); всю балансировку по vlessRoute и burstObservatory выполняет Xray на входной ноде.",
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

// Omitted fields keep their current values, including for older mode-only clients.
// Setting fingerprint to the empty string explicitly restores per-block defaults.
func Save(ctx context.Context, db *sql.DB, project, flow string, mode, fp *string) (Settings, time.Time, error) {
	return save(ctx, db, project, flow, mode, fp, nil, nil, nil, nil)
}

func save(ctx context.Context, db *sql.DB, project, flow string, mode, fp *string, disabled *bool, transport *XHTTP, relays *Relays, edit *relayEdit) (Settings, time.Time, error) {
	var cfg Settings
	var at time.Time
	if mode == nil && fp == nil && disabled == nil && transport == nil && relays == nil && edit == nil {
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
	var lockedID string
	if err = tx.QueryRowContext(ctx, `SELECT id FROM connection_bundles WHERE id=$1 AND project_id=$2 FOR UPDATE`, flow, project).Scan(&lockedID); err != nil {
		return cfg, at, err
	}
	if edit != nil || relays != nil {
		var native bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM connection_bundles b JOIN flow_graphs g ON g.bundle_id=b.id AND g.version_id=b.draft_version_id JOIN flow_blocks f ON f.graph_id=g.id WHERE b.id=$1 AND f.type='tcp_relay')`, flow).Scan(&native); err != nil {
			return cfg, at, err
		}
		if native {
			return cfg, at, errRelayChanged
		}
		// Invalidate the graph stamp held by any editor viewing legacy pairs.
		if _, err = tx.ExecContext(ctx, `UPDATE flow_graphs g SET updated_at=greatest(clock_timestamp(),g.updated_at+interval '1 microsecond') FROM connection_bundles b WHERE g.bundle_id=b.id AND b.id=$1 AND g.version_id=b.draft_version_id`, flow); err != nil {
			return cfg, at, err
		}
	}
	if edit != nil {
		relays, err = edit.apply(ctx, tx, project, flow)
		if err != nil {
			return cfg, at, err
		}
	} else if relays != nil && *relays != "" {
		targets, e := relayOptions(ctx, tx, project, flow)
		if e != nil {
			return cfg, at, e
		}
		wanted, e := relays.Decode()
		if e != nil {
			return cfg, at, e
		}
		for _, opt := range targets {
			if wanted[opt.Target] == opt.ID {
				delete(wanted, opt.Target)
			}
		}
		if len(wanted) != 0 {
			return cfg, at, tcprelay.ErrBinding
		}
	}
	cfg, at, err = saveLocked(ctx, tx, flow, mode, fp, disabled, transport, nil, relays)
	if err != nil {
		return cfg, at, err
	}
	return cfg, at, tx.Commit()
}

// The caller holds the bundle row lock. Mark a previously applied Flow dirty
// only when delivery settings actually change. A preset and a field edit use
// the same write path, with no intermediate state visible to compilation.
func saveLocked(ctx context.Context, tx *sql.Tx, flow string, mode, fp *string, disabled *bool, transport *XHTTP, balancer json.RawMessage, relays *Relays) (Settings, time.Time, error) {
	var before Settings
	err := tx.QueryRowContext(ctx, `SELECT mode,fingerprint,disable_xhttp_ping,xhttp,tcp_relays FROM axottle_flow_configurator WHERE bundle_id=$1`, flow).Scan(&before.Mode, &before.Fingerprint, &before.DisableXHTTPPing, &before.XHTTP, &before.Relays)
	if errors.Is(err, sql.ErrNoRows) {
		before.Mode = ConfiguratorModeInjectHosts
	} else if err != nil {
		return Settings{}, time.Time{}, err
	}
	cfg := before
	if relays != nil {
		cfg.Relays = *relays
	}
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
	err = tx.QueryRowContext(ctx, `INSERT INTO axottle_flow_configurator(bundle_id,mode,fingerprint,disable_xhttp_ping,xhttp,tcp_relays)
 VALUES($1,$2,$3,$4,$5::jsonb,$6) ON CONFLICT(bundle_id) DO UPDATE SET mode=excluded.mode,
 fingerprint=excluded.fingerprint,disable_xhttp_ping=excluded.disable_xhttp_ping,xhttp=excluded.xhttp,tcp_relays=excluded.tcp_relays,updated_at=now() RETURNING updated_at`, flow, cfg.Mode, cfg.Fingerprint, cfg.DisableXHTTPPing, cfg.XHTTP.raw(), string(cfg.Relays)).Scan(&at)
	if err != nil {
		return cfg, at, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE connection_bundles SET
 balancer_settings_json=coalesce($2::jsonb,balancer_settings_json),
 status=CASE WHEN status='applied' THEN 'ready_to_apply' ELSE status END,
 work_state=CASE WHEN work_state='applied' THEN 'dirty' ELSE work_state END, updated_at=now()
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
	if r.Method == http.MethodGet {
		cfg, at, err = Load(r.Context(), db, flow)
	} else {
		var body struct {
			Edit             *relayEdit     `json:"relay_edit"`
			Relays           *Relays        `json:"tcp_relays"`
			Mode             *string        `json:"mode"`
			Fingerprint      *string        `json:"fingerprint"`
			DisableXHTTPPing *bool          `json:"disable_xhttp_ping"`
			XHTTP            *XHTTP         `json:"xhttp"`
			Preset           *presetRequest `json:"preset"`
		}
		raw, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<10))
		if bodyErr := json.Unmarshal(raw, &body); !canEdit && (body.XHTTP != nil || body.Relays != nil || body.Edit != nil) {
			err = errPresetDenied
		} else if readErr != nil || bodyErr != nil {
			err = errInvalid
		} else if body.Edit != nil && (body.Relays != nil || body.Preset != nil || body.Mode != nil || body.Fingerprint != nil || body.DisableXHTTPPing != nil || body.XHTTP != nil) {
			err = errRelayEdit
		} else if body.Preset != nil {
			if !canEdit {
				err = errPresetDenied
			} else if body.Mode != nil || body.Fingerprint != nil || body.DisableXHTTPPing != nil || body.XHTTP != nil || body.Relays != nil {
				err = errPresetInvalid
			} else if err = changePreset(r.Context(), db, project, flow, *body.Preset); err == nil {
				cfg, at, err = Load(r.Context(), db, flow)
			}
		} else {
			cfg, at, err = save(r.Context(), db, project, flow, body.Mode, body.Fingerprint, body.DisableXHTTPPing, body.XHTTP, body.Relays, body.Edit)
		}
	}
	var presets []preset
	var bal json.RawMessage
	if err == nil && canEdit {
		presets, err = listPresets(r.Context(), db, project)
		if err == nil {
			err = db.QueryRowContext(r.Context(), `SELECT coalesce(balancer_settings_json,'{}'::jsonb) FROM connection_bundles WHERE project_id=$1 AND id=$2`, project, flow).Scan(&bal)
		}
	}
	if err != nil {
		status, msg := http.StatusServiceUnavailable, "Настройки конфигуратора недоступны."
		switch err {
		case tcprelay.ErrBinding, errRelayChanged:
			status, msg = 409, err.Error()
		case errInvalid, errPresetInvalid, errRelayEdit:
			status, msg = http.StatusBadRequest, err.Error()
		case errPresetDenied:
			status, msg = http.StatusForbidden, err.Error()
		case errPresetMissing:
			status, msg = http.StatusNotFound, err.Error()
		case errPresetExists:
			status, msg = http.StatusConflict, err.Error()
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
		return
	}
	result := map[string]any{"flow_id": flow, "mode": cfg.Mode, "fingerprint": cfg.Fingerprint, "disable_xhttp_ping": cfg.DisableXHTTPPing, "xhttp": cfg.XHTTP, "fingerprints": fingerprints, "modes": configuratorModeCatalog()}
	if canEdit {
		result["tcp_relays"] = cfg.Relays
		// The inspector may open before the bridge has been drawn. Only
		// editors can list verified project listeners. Keep the existing
		// per-entry filter for legacy clients and all settings mutations.
		var opts []tcprelay.Binding
		var e error
		if r.Method == http.MethodGet && r.URL.Query().Get("relay_scope") == "project" {
			opts, e = tcprelay.Available(r.Context(), db, project)
		} else {
			opts, e = relayOptions(r.Context(), db, project, flow)
		}
		if e == nil {
			result["relay_options"] = opts
		} else {
			result["relay_options_unavailable"] = true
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
