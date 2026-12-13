package geoassets

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// Preferences belong to the Direct revision, not the last successful remote
// publication. Saving a draft must work without contacting Remnawave.
const deliverySchema = `CREATE TABLE IF NOT EXISTS core_geo_delivery (
 project_id text PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
 options jsonb NOT NULL)`

func readDelivery(ctx context.Context, db *sql.DB, project string) (*clientOptions, error) {
	var raw []byte
	err := db.QueryRowContext(ctx, "SELECT options FROM core_geo_delivery WHERE project_id=$1", project).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	var opts clientOptions
	if err != nil || json.Unmarshal(raw, &opts) != nil {
		return nil, errStorage
	}
	return &opts, nil
}
func (o *clientOptions) normalizeDraft() error {
	o.Origin = ""
	o.Inline = true
	return o.selectClients()
}

func (o *clientOptions) selectClients() error {
	if o.All {
		o.Clients = nil
		for _, f := range formats {
			o.Clients = append(o.Clients, f.Key)
		}
	}
	if len(o.Clients) == 0 {
		return errors.New("Выберите хотя бы одно приложение.")
	}
	n := 0
	for _, f := range formats {
		if o.has(f.Key) {
			n++
		}
	}
	if n != len(o.Clients) || len(o.Sources) > 4 {
		return errors.New("Проверьте список приложений.")
	}
	for _, val := range []string{o.Page, o.Connection} {
		if val != "" && !resourceID.MatchString(val) {
			return errChanged
		}
	}
	for k, val := range o.Sources {
		if !slices.Contains([]string{"mihomo", "clash", "singbox", "stash"}, k) || val != "" && !resourceID.MatchString(val) {
			return errChanged
		}
	}
	return nil
}

func (o *clientOptions) exclude(key string) {
	o.Clients = slices.DeleteFunc(o.Clients, func(k string) bool { return k == key })
}

// Automatic selection is best effort for optional YAML / sing-box adapters.
// A missing native template cannot make the common Xray profile unusable.
// A manually chosen target must always either work or report an error.
func (o *clientOptions) prepare(ctx context.Context, s state, p remotePanel) (providers, []string, error) {
	var notes []string
	if o.Detect && o.native() {
		if o.Sources == nil {
			o.Sources = map[string]string{}
		}
		var catalog object
		for _, f := range formats {
			if !f.native() || !o.has(f.Key) || o.Sources[f.Key] != "" {
				continue
			}
			if catalog == nil {
				catalog, _ = p.request(ctx, tplPath, nil)
				if catalog == nil {
					catalog = object{}
				}
			}
			rows, _ := catalog["templates"].([]any)
			for _, raw := range rows {
				v, _ := raw.(object)
				if v["templateType"] == f.Type && v["name"] == "Default" && resourceID.MatchString(str(v, "uuid")) {
					o.Sources[f.Key] = str(v, "uuid")
					break
				}
			}
			if o.Sources[f.Key] == "" {
				if !o.All {
					return providers{}, nil, errors.New("Укажите шаблон " + f.Label + ".")
				}
				o.exclude(f.Key)
				notes = append(notes, f.Label+" пропущен. Шаблон Default недоступен.")
			}
		}
	}
	if !o.All || !o.native() {
		files, err := o.compile(ctx, s)
		return files, notes, err
	}
	files, err := compileProviders(ctx, s)
	if err != nil {
		for _, k := range []string{"mihomo", "clash", "singbox", "stash"} {
			o.exclude(k)
		}
		notes = append(notes, "Дополнительные наборы не собраны. "+err.Error())
		return providers{}, notes, nil
	}
	if files.ClashIssue != "" {
		o.exclude("clash")
		o.exclude("mihomo")
		o.exclude("stash")
		notes = append(notes, "Clash, Stash и Mihomo пропущены. "+files.ClashIssue)
	} else if files.LegacyIssue != "" && o.has("clash") {
		if files.Count == files.Regex {
			o.exclude("clash")
			notes = append(notes, "Классический Clash пропущен. "+files.LegacyIssue)
		} else {
			notes = append(notes, "Классический Clash получит правила без регулярных выражений.")
		}
	}
	return files, notes, nil
}

func (b publication) incy() string {
	// INCY accepts an inline Base64 routing profile. Keep the profile byte for
	// byte identical to Happ, without a second URL or polling interval.
	return strings.TrimPrefix(b.happ(), "happ://routing/onadd/")
}
