package coredata

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2/internal/audit"
	"github.com/looksmm/AxottleV2/internal/projects"
)

var ErrInvalidPreference = errors.New("invalid preference")
var preferenceKeys = map[string]int{"panel.name": 120, "panel.language": 16, "panel.timezone": 80}

type PreferencePatch struct {
	Settings map[string]string `json:"settings"`
	Expected map[string]string `json:"expected"`
}

var ErrPreferenceChanged = errors.New("Эти настройки изменились в другом окне. Обновите страницу и проверьте значения.")
const DefaultPanelName = "AxottleV2"

var preferenceDefaults = map[string]string{"panel.name": DefaultPanelName, "panel.language": "ru", "panel.timezone": "UTC"}

func SavePreferences(ctx context.Context, database *sql.DB, patch PreferencePatch, actor string) error {
	settings := patch.Settings
	for key, value := range settings {
		limit, ok := preferenceKeys[key]
		if !ok || len(value) > limit {
			return fmt.Errorf("%w: %s", ErrInvalidPreference, "unknown or invalid preference")
		}
		if key == "panel.language" && value != "ru" && value != "en" {
			return fmt.Errorf("%w: %s", ErrInvalidPreference, "unsupported panel language")
		}
		if key == "panel.timezone" {
			if _, err := time.LoadLocation(value); err != nil {
				return fmt.Errorf("%w: %s", ErrInvalidPreference, "unknown timezone")
			}
		}
		if key == "panel.name" && strings.TrimSpace(value) == "" {
			return fmt.Errorf("%w: %s", ErrInvalidPreference, "panel name is required")
		}
	}
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A preference may still be using its built-in default, so FOR UPDATE
	// alone cannot protect concurrent inserts for the same key.
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext('axottle.settings.general'))"); err != nil {
		return err
	}
	before, after := map[string]string{}, map[string]string{}
	for key, value := range settings {
		var old string
		err = tx.QueryRowContext(ctx, `SELECT value_json #>> '{}' FROM system_settings WHERE key=$1 FOR UPDATE`, key).Scan(&old)
		if errors.Is(err, sql.ErrNoRows) {
			old = preferenceDefaults[key]
		} else if err != nil {
			return err
		}
		if patch.Expected != nil {
			expected, ok := patch.Expected[key]
			if !ok {
				return fmt.Errorf("%w: missing previous preference", ErrInvalidPreference)
			}
			if old != expected {
				return ErrPreferenceChanged
			}
		}
		if old == value {
			continue
		}
		before[key], after[key] = old, value
		raw, _ := json.Marshal(value)
		if _, err = tx.ExecContext(ctx, `INSERT INTO system_settings(key,value_json) VALUES($1,$2::jsonb) ON CONFLICT(key) DO UPDATE SET value_json=EXCLUDED.value_json,updated_at=NOW()`, key, string(raw)); err != nil {
			return err
		}
	}
	if len(after) > 0 {
		entry := audit.Entry{ActorType: "admin", ActorID: actor, Action: "settings.updated", ResourceType: "settings", ResourceID: "general", Summary: "Изменены общие настройки панели", Before: before, After: after}
		if err = audit.WriteTx(projects.WithoutWorkspace(ctx), tx, entry.WithDiff(nil)); err != nil {
			return err
		}
	}
	return tx.Commit()
}
