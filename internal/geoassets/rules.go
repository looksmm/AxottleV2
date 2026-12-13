package geoassets

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Remnawave accepts the whole responseRules object on PATCH. Preserve unknown
// fields, other clients, rule order and header order. Send no other settings.
type object = map[string]any

const happRuleName = "Axottle · Happ Direct"

var (
	errChanged      = errors.New("Правила изменились. Обновите список и проверьте выбор.")
	errDrift        = errors.New("Связанное правило изменено в Remnawave. Axottle не перезапишет его. Проверьте правило и при необходимости снимите привязку.")
	errInvalidRules = errors.New("Не удалось прочитать правила выдачи Remnawave. Проверьте их формат и версию.")
)

func digest(v any) string {
	raw, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

type ruleset struct {
	id            string
	config        object
	rules         []any
	globalRouting bool
}
type ruleChoice struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Position   int    `json:"position"`
	Selectable bool   `json:"selectable"`
	HappOnly   bool   `json:"happ_only"`
	Header     bool   `json:"header"`
	Matches    bool   `json:"matches"`
}

func parseRules(settings object) (*ruleset, error) {
	id, _ := settings["uuid"].(string)
	config, _ := settings["responseRules"].(object)
	list, _ := config["rules"].([]any)
	if id == "" || config["version"] != "1" || len(list) == 0 {
		return nil, errInvalidRules
	}
	s := &ruleset{id: id, config: config, rules: list}
	for _, raw := range list {
		rule, _ := raw.(object)
		name, _ := rule["name"].(string)
		_, enabled := rule["enabled"].(bool)
		_, conditions := rule["conditions"].([]any)
		typ, _ := rule["responseType"].(string)
		if name == "" || !enabled || !conditions || typ == "" {
			return nil, errInvalidRules
		}
	}
	headers, _ := settings["customResponseHeaders"].(object)
	for k := range headers {
		if strings.EqualFold(k, "routing") {
			s.globalRouting = true
		}
	}
	return s, nil
}

func (s *ruleset) revision() string { return digest([]any{s.id, s.config, s.globalRouting}) }

// No stable rule IDs exist. Duplicate names are ambiguous after reordering.
func (s *ruleset) find(name string) int {
	index := -1
	for i, r := range s.rules {
		if r.(object)["name"] == name {
			if index >= 0 {
				return -2
			}
			index = i
		}
	}
	return index
}

func happOnly(rule object) bool {
	conditions, _ := rule["conditions"].([]any)
	if len(conditions) == 0 {
		return false
	}
	for _, raw := range conditions {
		c, _ := raw.(object)
		name, _ := c["headerName"].(string)
		value, _ := c["value"].(string)
		op, _ := c["operator"].(string)
		match := strings.EqualFold(name, "user-agent") && (strings.EqualFold(value, "happ") || strings.HasPrefix(strings.ToLower(value), "happ/")) &&
			(op == "STARTS_WITH" || op == "EQUALS")
		if rule["operator"] == "AND" && match {
			return true
		}
		if rule["operator"] != "AND" && !match {
			return false
		}
	}
	return rule["operator"] == "OR"
}

// Get the original header slot without exposing values to the editor.
func headerSlot(rule object) ([]any, int, error) {
	mods, ok := rule["responseModifications"].(object)
	if !ok && rule["responseModifications"] != nil {
		return nil, -1, errInvalidRules
	}
	list, ok := mods["headers"].([]any)
	if !ok && mods["headers"] != nil {
		return nil, -1, errInvalidRules
	}
	slot := -1
	for i, v := range list {
		h, _ := v.(object)
		key, _ := h["key"].(string)
		if key == "" {
			return nil, -1, errInvalidRules
		}
		if strings.EqualFold(key, "routing") {
			if slot != -1 {
				return nil, -1, errors.New("В правиле несколько заголовков routing. Устраните дубликаты в Remnawave.")
			}
			slot = i
		}
	}
	return list, slot, nil
}

func (s *ruleset) choices(value string) []ruleChoice {
	counts := map[string]int{}
	for _, v := range s.rules {
		counts[v.(object)["name"].(string)]++
	}
	out := []ruleChoice{}
	for i, v := range s.rules {
		r := v.(object)
		name, typ := r["name"].(string), r["responseType"].(string)
		if typ != "XRAY_JSON" || r["enabled"] != true {
			continue
		}
		headers, slot, err := headerSlot(r)
		c := ruleChoice{Name: name, Type: typ, Position: i + 1, HappOnly: happOnly(r), Selectable: counts[name] == 1 && err == nil, Header: slot >= 0}
		if c.Header {
			c.Matches = headers[slot].(object)["value"] == value
		}
		out = append(out, c)
	}
	return out
}

func (s *ruleset) insertion() int {
	for i, raw := range s.rules {
		r := raw.(object)
		if r["enabled"] == true && (r["responseType"] == "XRAY_JSON" || r["responseType"] == "XRAY_BASE64" || len(r["conditions"].([]any)) == 0) {
			return i
		}
	}
	return len(s.rules)
}

func (s *ruleset) change(name, value string, create, shared bool) (object, error) {
	if create {
		if s.find(happRuleName) != -1 {
			return nil, errChanged
		}
		name = happRuleName
		r := object{"name": name, "enabled": true, "operator": "AND", "responseType": "XRAY_JSON",
			"conditions": []any{object{"headerName": "user-agent", "operator": "STARTS_WITH", "value": "Happ", "caseSensitive": false}}}
		s.rules = slices.Insert(s.rules, s.insertion(), any(r))
		s.config["rules"] = s.rules
	}
	i := s.find(name)
	if i < 0 {
		return nil, errChanged
	}
	rule := s.rules[i].(object)
	if rule["enabled"] != true || rule["responseType"] != "XRAY_JSON" {
		return nil, errChanged
	}
	if !happOnly(rule) && !shared {
		return nil, errors.New("Правило может охватывать другие приложения. Подтвердите область действия.")
	}
	headers, slot, err := headerSlot(rule)
	if err != nil {
		return nil, err
	}
	mods, _ := rule["responseModifications"].(object)
	if mods == nil {
		mods = object{}
		rule["responseModifications"] = mods
	}
	if slot < 0 {
		headers = append(headers, object{"key": "routing", "value": value})
	} else {
		headers[slot].(object)["value"] = value
	}
	mods["headers"] = headers
	return rule, nil
}
