// Package subpage edits a single existing Remnawave subscription page.
// Remnawave owns both the settings and the HTML delivered to subscribers.
package subpage

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/looksmm/AxottleV2/internal/remnapage"
)

type object = remnapage.Object

// Only these fields cross the editor boundary. In particular SVG markup,
// subscription links and import templates are never interpreted by Axottle.
type Settings struct {
	Brand       string           `json:"brand"`
	Logo        string           `json:"logo"`
	Support     string           `json:"support"`
	Title       string           `json:"title"`
	Description string           `json:"description"`
	Info        string           `json:"info"`
	Guide       string           `json:"guide"`
	HideLink    bool             `json:"hide_link"`
	ShowKeys    bool             `json:"show_keys"`
	Apps        map[string][]App `json:"apps"`
}
type App struct {
	Index    int     `json:"index"`
	Name     string  `json:"name"`
	Featured bool    `json:"featured"`
	Blocks   []Block `json:"blocks"`
}
type Block struct {
	Title       map[string]string `json:"title"`
	Description map[string]string `json:"description"`
	Buttons     []Button          `json:"buttons"`
	Color       string            `json:"color,omitempty"`
}
type Button struct {
	Type string            `json:"type,omitempty"`
	Text map[string]string `json:"text"`
	URL  string            `json:"url,omitempty"`
}

var invalid = errors.New("Проверьте поля и порядок приложений. Обновите страницу, если её меняли в Remnawave.")

func section(m object, k string) object { v, _ := m[k].(object); return v }
func text(m object, k string) string    { v, _ := m[k].(string); return v }
func flag(m object, k string) bool      { v, _ := m[k].(bool); return v }
func list(m object, k string) []any     { v, _ := m[k].([]any); return v }
func translations(m object, key string) map[string]string {
	result := map[string]string{}
	for lang, v := range section(m, key) {
		if s, ok := v.(string); ok {
			result[lang] = s
		}
	}
	return result
}
func Read(cfg object) (Settings, error) {
	b, u, s, p := section(cfg, "brandingSettings"), section(cfg, "uiConfig"), section(cfg, "baseSettings"), section(cfg, "platforms")
	if text(cfg, "version") != "1" || b == nil || u == nil || s == nil || p == nil {
		return Settings{}, remnapage.ErrInvalid
	}
	out := Settings{Brand: text(b, "title"), Logo: text(b, "logoUrl"), Support: text(b, "supportUrl"), Title: text(s, "metaTitle"), Description: text(s, "metaDescription"), Info: text(u, "subscriptionInfoBlockType"), Guide: text(u, "installationGuidesBlockType"), HideLink: flag(s, "hideGetLinkButton"), ShowKeys: flag(s, "showConnectionKeys"), Apps: map[string][]App{}}
	for platform := range p {
		apps := list(section(p, platform), "apps")
		if apps == nil {
			return Settings{}, remnapage.ErrInvalid
		}
		out.Apps[platform] = make([]App, 0, len(apps))
		for i, item := range apps {
			raw, ok := item.(object)
			if !ok || text(raw, "name") == "" {
				return Settings{}, remnapage.ErrInvalid
			}
			a := App{Index: i, Name: text(raw, "name"), Featured: flag(raw, "featured"), Blocks: []Block{}}
			for _, v := range list(raw, "blocks") {
				block, ok := v.(object)
				if !ok {
					return Settings{}, remnapage.ErrInvalid
				}
				entry := Block{Color: text(block, "svgIconColor"), Title: translations(block, "title"), Description: translations(block, "description"), Buttons: []Button{}}
				for _, v := range list(block, "buttons") {
					button, ok := v.(object)
					if !ok {
						return Settings{}, remnapage.ErrInvalid
					}
					target := Button{Type: text(button, "type"), Text: translations(button, "text")}
					if text(button, "type") == "external" {
						target.URL = text(button, "link")
					}
					entry.Buttons = append(entry.Buttons, target)
				}
				a.Blocks = append(a.Blocks, entry)
			}
			out.Apps[platform] = append(out.Apps[platform], a)
		}
	}
	return out, nil
}
func https(s string) bool {
	u, e := url.Parse(s)
	return e == nil && len(s) <= 2048 && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && !strings.ContainsAny(s, "\\ \r\n\t")
}
func plain(s string, limit int) bool {
	return utf8.RuneCountInString(s) <= limit && strings.IndexFunc(s, unicode.IsControl) < 0 && !strings.ContainsAny(s, "<>")
}
func setText(m object, key string, original, next map[string]string) error {
	if len(original) != len(next) {
		return invalid
	}
	for lang, was := range original {
		s, ok := next[lang]
		if !ok {
			return invalid
		}
		if was == s {
			continue
		}
		if len(s) > 16000 || strings.ContainsAny(s, "<>\x00") {
			return invalid
		}
		section(m, key)[lang] = s
	}
	return nil
}

// Only author new RGB values. Existing named colors and formats from
// Remnawave are preserved, including edits from older panel clients.
var guideColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func mergeApp(m object, was, next App) error {
	if next.Name != was.Name || len(next.Blocks) != len(was.Blocks) {
		return invalid
	}
	if next.Featured != was.Featured {
		m["featured"] = next.Featured
	}
	for i, b := range next.Blocks {
		old := was.Blocks[i]
		raw := list(m, "blocks")[i].(object)
		if b.Color != "" && b.Color != old.Color {
			if !guideColor.MatchString(b.Color) {
				return invalid
			}
			raw["svgIconColor"] = b.Color
		}
		if len(b.Buttons) != len(old.Buttons) || setText(raw, "title", old.Title, b.Title) != nil || setText(raw, "description", old.Description, b.Description) != nil {
			return invalid
		}
		for j, button := range b.Buttons {
			orig := old.Buttons[j]
			entry := list(raw, "buttons")[j].(object)
			if (button.Type != "" && button.Type != orig.Type) || setText(entry, "text", orig.Text, button.Text) != nil {
				return invalid
			}
			if button.URL != orig.URL {
				if text(entry, "type") != "external" || !https(button.URL) {
					return invalid
				}
				entry["link"] = button.URL
			}
		}
	}
	return nil
}

// Merge always starts from the fresh complete document. Match apps by their
// original array positions so equal display names cannot swap configurations.
func Merge(cfg object, next Settings) (object, error) {
	old, err := Read(cfg)
	if err != nil {
		return nil, err
	}
	if len(next.Apps) != len(old.Apps) || strings.TrimSpace(next.Brand) == "" ||
		next.Brand != old.Brand && !plain(next.Brand, 128) || next.Title != old.Title && !plain(next.Title, 256) ||
		next.Description != old.Description && !plain(next.Description, 1024) ||
		next.Logo != old.Logo && next.Logo != "" && !https(next.Logo) || next.Support != old.Support && !https(next.Support) ||
		!slices.Contains([]string{"collapsed", "expanded", "cards", "hidden"}, next.Info) ||
		!slices.Contains([]string{"cards", "accordion", "timeline", "minimal"}, next.Guide) {
		return nil, invalid
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, invalid
	}
	var out object
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if dec.Decode(&out) != nil {
		return nil, invalid
	}
	b, u, s, p := section(out, "brandingSettings"), section(out, "uiConfig"), section(out, "baseSettings"), section(out, "platforms")
	b["title"], b["logoUrl"], b["supportUrl"] = next.Brand, next.Logo, next.Support
	u["subscriptionInfoBlockType"], u["installationGuidesBlockType"] = next.Info, next.Guide
	s["metaTitle"], s["metaDescription"], s["showConnectionKeys"], s["hideGetLinkButton"] = next.Title, next.Description, next.ShowKeys, next.HideLink
	for key, prev := range old.Apps {
		apps, exists := next.Apps[key]
		if !exists || len(apps) != len(prev) {
			return nil, invalid
		}
		os := section(p, key)
		before := list(os, "apps")
		after := make([]any, len(prev))
		seen := make([]bool, len(prev))
		for pos, item := range apps {
			i := item.Index
			if i < 0 || i >= len(prev) || seen[i] {
				return nil, invalid
			}
			seen[i] = true
			entry := before[i].(object)
			if err := mergeApp(entry, prev[i], item); err != nil {
				return nil, err
			}
			after[pos] = entry
		}
		os["apps"] = after
	}
	return out, nil
}
