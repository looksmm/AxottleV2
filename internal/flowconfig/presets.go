package flowconfig

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Presets contain only delivery settings. Block IDs, squad assignments and
// connection credentials must never be copied between Flows.
type preset struct {
	Settings
	Name     string          `json:"name"`
	Balancer json.RawMessage `json:"balancer_settings"`
}

type presetRequest struct {
	Action string `json:"action"`
	Name   string `json:"name"`
}

var recommended = preset{
	Settings: Settings{Mode: ConfiguratorModeInjectHosts, Fingerprint: "firefox"},
	Name:     "Прямые выходы с резервом через РФ",
	Balancer: json.RawMessage(`{
   "strategy":{"type":"leastPing"},
   "pingConfig":{"destination":"https://www.gstatic.com/generate_204","httpMethod":"HEAD","interval":"15s","timeout":"5s","sampling":3}
 }`),
}

// BalancerJSON gives new Flows an explicit strategy, independent of pool defaults.
// Keep custom probes and any deliberately selected alternative strategy.
func BalancerJSON(settings map[string]any, creating bool) json.RawMessage {
	if creating && len(settings) == 0 {
		return slices.Clone(recommended.Balancer)
	}
	strategy, _ := settings["strategy"].(map[string]any)
	kind, _ := strategy["type"].(string)
	if kind == "leastPing" || (creating && kind == "") {
		settings = maps.Clone(settings)
		settings["strategy"] = map[string]any{"type": "leastPing"}
	}
	raw, _ := json.Marshal(settings)
	return raw
}

var (
	errPresetMissing = errors.New("Шаблон не найден в этом проекте.")
	errPresetExists  = errors.New("Шаблон с таким именем уже есть. Выберите его и нажмите «Обновить».")
	errPresetInvalid = errors.New("Проверьте действие и название шаблона. Допустимо от 1 до 64 символов.")
	errPresetDenied  = errors.New("Для работы с шаблонами нужно право редактирования Flow.")
)

func listPresets(ctx context.Context, db *sql.DB, project string) ([]preset, error) {
	rows, err := db.QueryContext(ctx, `SELECT name,mode,fingerprint,disable_xhttp_ping,xhttp,balancer_settings FROM axottle_flow_presets
 WHERE project_id=$1 ORDER BY lower(name),name`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []preset{}
	for rows.Next() {
		var p preset
		if err := rows.Scan(&p.Name, &p.Mode, &p.Fingerprint, &p.DisableXHTTPPing, &p.XHTTP, &p.Balancer); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func changePreset(ctx context.Context, db *sql.DB, project, flow string, req presetRequest) error {
	name := strings.TrimSpace(req.Name)
	if req.Action != "recommend" && req.Action != "least_ping" && (name == "" || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, unicode.IsControl) >= 0) {
		return errPresetInvalid
	}
	if err := Ensure(ctx, db); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Lock the Flow before reading its settings to take one consistent snapshot
	// and to make applying a preset atomic with respect to the native editor.
	var bal json.RawMessage
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(balancer_settings_json,'{}'::jsonb) FROM connection_bundles
 WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, flow).Scan(&bal); err != nil {
		return err
	}
	switch req.Action {
	case "create", "update":
		var cfg Settings
		err = tx.QueryRowContext(ctx, `SELECT mode,fingerprint,disable_xhttp_ping,xhttp FROM axottle_flow_configurator WHERE bundle_id=$1 FOR UPDATE`, flow).Scan(&cfg.Mode, &cfg.Fingerprint, &cfg.DisableXHTTPPing, &cfg.XHTTP)
		if errors.Is(err, sql.ErrNoRows) {
			cfg.Mode = ConfiguratorModeInjectHosts
		} else if err != nil {
			return err
		}
		var result sql.Result
		if req.Action == "create" {
			result, err = tx.ExecContext(ctx, `INSERT INTO axottle_flow_presets (project_id,name,mode,fingerprint,balancer_settings,disable_xhttp_ping,xhttp)
   VALUES($1,$2,$3,$4,$5::jsonb,$6,$7::jsonb) ON CONFLICT DO NOTHING`, project, name, cfg.Mode, cfg.Fingerprint, string(bal), cfg.DisableXHTTPPing, cfg.XHTTP.raw())
		} else {
			result, err = tx.ExecContext(ctx, `UPDATE axottle_flow_presets SET mode=$3,fingerprint=$4,balancer_settings=$5::jsonb,disable_xhttp_ping=$6,xhttp=$7::jsonb
    WHERE project_id=$1 AND name=$2`, project, name, cfg.Mode, cfg.Fingerprint, string(bal), cfg.DisableXHTTPPing, cfg.XHTTP.raw())
		}
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			if req.Action == "create" {
				return errPresetExists
			}
			return errPresetMissing
		}
	case "delete":
		result, err := tx.ExecContext(ctx, `DELETE FROM axottle_flow_presets WHERE project_id=$1 AND name=$2`, project, name)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return errPresetMissing
		}
	case "least_ping":
		var settings map[string]json.RawMessage
		if json.Unmarshal(bal, &settings) != nil || settings == nil {
			return errInvalid
		}
		settings["strategy"] = json.RawMessage(`{"type":"leastPing"}`)
		bal, err = json.Marshal(settings)
		if err != nil {
			return err
		}
		if _, _, err = saveLocked(ctx, tx, flow, nil, nil, nil, nil, bal, nil); err != nil {
			return err
		}
	case "apply", "recommend":
		p := recommended
		if req.Action == "apply" {
			err = tx.QueryRowContext(ctx, `SELECT mode,fingerprint,disable_xhttp_ping,xhttp,balancer_settings FROM axottle_flow_presets WHERE project_id=$1 AND name=$2 FOR SHARE`, project, name).Scan(&p.Mode, &p.Fingerprint, &p.DisableXHTTPPing, &p.XHTTP, &p.Balancer)
			if errors.Is(err, sql.ErrNoRows) {
				return errPresetMissing
			}
			if err != nil {
				return err
			}
		}
		if !slices.Contains(validConfiguratorModes, p.Mode) || (p.Fingerprint != "" && !slices.Contains(fingerprints, p.Fingerprint)) {
			return errInvalid
		}
		if _, _, err = saveLocked(ctx, tx, flow, &p.Mode, &p.Fingerprint, &p.DisableXHTTPPing, &p.XHTTP, p.Balancer, nil); err != nil {
			return err
		}
	default:
		return errPresetInvalid
	}
	return tx.Commit()
}
