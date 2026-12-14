package geoassets

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"time"
)

//go:embed install.html
var installHTML string
var installPage = template.Must(template.New("direct").Parse(installHTML))
var profileKey = regexp.MustCompile(`^[0-9a-f]{32}$`)

type installOption struct {
	Label, Help, File string
	Import, Off       template.URL
}

func (b publication) install() []installOption {
	items := []installOption{}
	for _, f := range formats {
		if !b.Options.has(f.Key) {
			continue
		}
		item := installOption{Label: f.Label}
		if b.Policy.Inline() && !f.native() {
			item.Help = "Правила уже встроены в JSON. Обновите подписку в приложении."
			if f.Key == "xray" {
				item.File = "xray.json"
			}
			items = append(items, item)
			continue
		}
		switch f.Key {
		case "happ":
			item.Help = "Для JSON-подписки обновите подписку в Happ. Профилем управляет провайдер. Ручной импорт и отключение доступны только в обычном режиме."
			item.Import = template.URL(b.happ())
			item.Off = "happ://routing/off"
		case "incy":
			item.Help = "Добавьте профиль с обновлением по ссылке. Встроенную маршрутизацию можно отключить в приложении."
			item.Import = template.URL("incy://autorouting/onadd/" + b.link() + "profile.json")
			item.Off = "incy://routing/off"
			if b.Options.Inline {
				item.Import = template.URL("incy://routing/onadd/" + b.incy())
				item.Help = "Тот же профиль Direct приходит в подписке. Для ручной установки добавьте профиль в INCY."
			}
			item.File = "profile.json"
		case "xray":
			item.Help = "Обновите JSON-подписку. Для ручной настройки добавьте правила перед общим маршрутом в routing.rules. Нужен выход direct и обе базы. Файл содержит только правила."
			item.File = "xray.json"
		case "mihomo", "clash", "stash":
			item.Help = "Обновите подписку. Для ручной настройки добавьте источник типа http с behavior classical в rule-providers и правило RULE-SET,axottle-direct,DIRECT,no-resolve перед MATCH. Для отключения уберите правило."
			item.File = "rules.yaml"
			if f.Key == "clash" {
				item.File = "classic.yaml"
			}
		case "singbox":
			item.Help = "Обновите подписку. Для ручной настройки добавьте ссылку как удалённый rule-set формата source и направьте совпадения в direct. Для отключения удалите это правило."
			item.File = "rules.json"
		}
		if b.Policy.Default && (f.Key == "happ" || f.Key == "incy") {
			item.Help = "Обновите подписку. Профиль передаёт адреса геобаз и настройки DNS. Правила Default встроены в полные конфигурации Xray."
		}
		items = append(items, item)
	}
	return items
}

// Only the projected routing artifacts are served. A subscription URL or user
// identity is never part of these shared resources.
func Public(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "GET" && r.Method != "HEAD" {
		w.WriteHeader(405)
		return
	}
	token, file, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/routing/"), "/")
	if !ok || !profileKey.MatchString(token) || db == nil {
		http.NotFound(w, r)
		return
	}
	var raw []byte
	var b publication
	if db.QueryRowContext(r.Context(), "SELECT meta FROM core_geo_clients WHERE token=$1", token).Scan(&raw) != nil || json.Unmarshal(raw, &b) != nil || b.Key != token || !validPolicyTag(b.Tag) || b.Policy.Inline() != (b.Tag == InlineTag) {
		http.NotFound(w, r)
		return
	}
	o := b.Options
	var data []byte
	typ := "application/json; charset=utf-8"
	switch {
	case file == "":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		_ = installPage.Execute(w, object{"Tag": b.Tag, "Apps": b.install(), "Auto": o.Detect, "Dates": o.Updates, "Geo": !b.Policy.Inline() && (o.has("xray") || o.has("happ") || o.has("incy"))})
		return
	case file == "profile.json" && !b.Policy.Inline() && o.has("incy"):
		data, _ = base64.StdEncoding.DecodeString(strings.TrimPrefix(b.happ(), "happ://routing/onadd/"))
	case file == "xray.json" && o.has("xray"):
		data, _ = json.MarshalIndent(object{"routing": object{"rules": b.Policy.Rules()}}, "", "  ")
	case file == "rules.json" && o.has("singbox"), file == "classic.yaml" && o.has("clash"), file == "rules.yaml" && (o.has("clash") || o.has("mihomo") || o.has("stash")):
		query := "SELECT sing FROM core_geo_clients WHERE token=$1"
		if file == "rules.yaml" || file == "classic.yaml" {
			query = "SELECT clash FROM core_geo_clients WHERE token=$1"
			typ = "text/yaml; charset=utf-8"
		}
		if db.QueryRowContext(r.Context(), query, token).Scan(&data) != nil || len(data) == 0 {
			http.NotFound(w, r)
			return
		}
		if file == "classic.yaml" {
			var filtered bytes.Buffer
			for line := range bytes.Lines(data) {
				if !bytes.HasPrefix(line, []byte(`  - "DOMAIN-REGEX,`)) {
					filtered.Write(line)
				}
			}
			data = filtered.Bytes()
		}
	case !b.Policy.Inline() && (file == "geoip.dat" || file == "geosite.dat") && (o.has("incy") || o.has("happ") || o.has("xray")):
		http.Redirect(w, r, "https://github.com/"+repo+"/releases/download/"+b.Tag+"/"+file, http.StatusFound)
		return
	default:
		http.NotFound(w, r)
		return
	}
	etag := "\"" + digest([]any{b.Version, b.Tag, b.Updated, file}) + "\""
	w.Header().Set("Content-Type", typ)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Write(data)
}

// Daily updates use the published policy only. The draft, selected Flows and
// remote settings are never read from or written to by this worker.
func StartClientUpdates(ctx context.Context, db *sql.DB) {
	go func() {
		timer := time.NewTimer(time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				updateDue(ctx, db)
				timer.Reset(time.Hour)
			}
		}
	}()
}
func updateDue(ctx context.Context, db *sql.DB) {
	var present bool
	if db.QueryRowContext(ctx, "SELECT to_regclass('core_geo_clients') IS NOT NULL").Scan(&present) != nil || !present {
		return
	}
	rows, err := db.QueryContext(ctx, `SELECT project_id,meta FROM core_geo_clients WHERE checked_at<now()-interval '24 hours' AND meta->'Options'->>'updates'='true' AND meta->>'Pending'='false'`)
	if err != nil {
		return
	}
	due := map[string]publication{}
	for rows.Next() {
		var id string
		var raw []byte
		var b publication
		if rows.Scan(&id, &raw) == nil && json.Unmarshal(raw, &b) == nil && b.Options.Updates && !b.Pending && !b.Policy.Inline() {
			due[id] = b
		}
	}
	rows.Close()
	if len(due) == 0 {
		return
	}
	latest, e := Check(ctx, "")
	for id, b := range due {
		var files providers
		policy := b.Policy
		err = e
		if err == nil && latest.Tag > b.Tag {
			policy.Tag = latest.Tag
			if err = policy.Normalize(latest); err == nil {
				files, err = b.Options.compile(ctx, state{Policy: policy, Release: latest})
			}
		}
		tx, errLock := clientLockForUpdates(ctx, db)
		if errLock != nil {
			continue
		}
		current, errRead := getPublication(ctx, tx, id)
		if errRead == nil && digest(current) == digest(b) {
			if err == nil && latest.Tag > b.Tag {
				b.Policy = policy
				b.Tag = latest.Tag
				b.Note = ""
				b.Updated = time.Now().UTC()
				_ = b.store(ctx, db, id, &files, false)
			} else {
				b.Note = ""
				if err != nil {
					b.Note = "Базы оставлены на предыдущей версии. " + err.Error()
				}
				raw, _ := json.Marshal(b)
				_, _ = db.ExecContext(ctx, "UPDATE core_geo_clients SET checked_at=now(),meta=$2 WHERE project_id=$1 AND token=$3", id, string(raw), b.Key)
			}
		}
		tx.Rollback()
	}
}
