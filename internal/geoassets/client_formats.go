package geoassets

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

const providerTag = "axottle-direct"

type clientFormat struct{ Key, Label, Type, Pattern string }

var formats = []clientFormat{
	{"happ", "Happ", "XRAY_JSON", `^happ(?:[/ ._-]|$)`},
	{"incy", "INCY", "XRAY_JSON", `^incy(?:[/ ._-]|$)`},
	{"xray", "Xray JSON", "XRAY_JSON", `^(?:v2rayng|v2raytun|v2rayn)(?:[/ ._-]|$)`},
	{"mihomo", "Mihomo", "MIHOMO", `^(?:flclash|rabbit|mihomo|clash(?:-verge|-nyanpasu|x meta|[-.]?meta)|koala-clash|prizrak-box|flowvy|murge)`},
	{"stash", "Stash", "STASH", `^stash`},
	{"clash", "Clash", "CLASH", `^clash(?:[/ .]|$)`},
	{"singbox", "sing-box", "SINGBOX", `^(?:sfa|sfi|sfm|sft|karing|sing-?box)(?:[/ ._-]|$)`},
}

func (f clientFormat) native() bool { return f.Type != "XRAY_JSON" }
func (f clientFormat) rule(b *publication, happ string) object {
	rule := object{"name": "Axottle " + b.Key[:12] + " " + f.Key, "enabled": true, "operator": "AND", "responseType": f.Type, "conditions": []any{object{"headerName": "user-agent", "operator": "REGEX", "value": f.Pattern, "caseSensitive": false}}}
	if b.Policy.Inline() && !f.native() {
		return rule
	}
	mods := object{}
	switch f.Key {
	case "happ":
		mods["headers"] = []any{object{"key": "routing", "value": happ}}
	case "incy":
		if b.Options.Inline {
			mods["headers"] = []any{object{"key": "routing", "value": b.incy()}}
			break
		}
		mods["headers"] = []any{object{"key": "autorouting", "value": "incy://autorouting/onadd/" + b.link() + "profile.json"}}
	case "xray":
		return rule // Keep the host's own template, including Flow balancers.
	default:
		mods["subscriptionTemplate"] = b.templateName(f)
	}
	rule["responseModifications"] = mods
	return rule
}

// Put new client-specific branches before the first applicable format or
// catch-all, leaving browser and access-control rules higher in the chain.
func insertClientRule(s *ruleset, f clientFormat, r object) int {
	pos := len(s.rules)
	for i, raw := range s.rules {
		old := raw.(object)
		if old["enabled"] != true {
			continue
		}
		if old["responseType"] == f.Type || old["responseType"] == "XRAY_BASE64" || len(old["conditions"].([]any)) == 0 {
			pos = i
			break
		}
	}
	s.rules = slices.Insert(s.rules, pos, any(r))
	s.config["rules"] = s.rules
	return pos + 1
}
func yamlField(n *yaml.Node, k string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == k {
			return n.Content[i+1]
		}
	}
	return nil
}
func yamlAppend(n *yaml.Node, k string, v *yaml.Node) {
	n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, v)
}

var errTemplate = errors.New("Шаблон несовместим с Direct. Проверьте раздел правил и выход direct либо выберите другой шаблон.")

// Work on a private copy. Keep null proxy slots, groups, remnawave mappings,
// existing rule providers, and all prior explicit rules before MATCH.
func yamlTemplate(encoded, link string, legacy bool) (string, error) {
	file := "rules.yaml"
	if legacy {
		file = "classic.yaml"
	}
	raw, e := base64.StdEncoding.DecodeString(encoded)
	if e != nil {
		return "", errTemplate
	}
	var doc yaml.Node
	var validate map[string]any
	if yaml.Unmarshal(raw, &doc) != nil || len(doc.Content) != 1 || yaml.Unmarshal(raw, &validate) != nil {
		return "", errTemplate
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return "", errTemplate
	}
	rules := yamlField(root, "rules")
	if rules == nil || rules.Kind != yaml.SequenceNode {
		return "", errTemplate
	}
	prov := yamlField(root, "rule-providers")
	if prov == nil {
		prov = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		yamlAppend(root, "rule-providers", prov)
	}
	if prov.Kind != yaml.MappingNode || yamlField(prov, providerTag) != nil {
		return "", errTemplate
	}
	var entry yaml.Node
	if entry.Encode(object{"type": "http", "behavior": "classical", "url": link + file, "interval": 86400, "path": "./rules/axottle-" + digest(link)[:16] + ".yaml"}) != nil {
		return "", errTemplate
	}
	yamlAppend(prov, providerTag, &entry)
	// A stock Stash template sends LAN destinations through GEOIP. Keep
	// that exception at the same priority, even without a database.
	for i := len(rules.Content) - 1; i >= 0; i-- {
		x := rules.Content[i]
		if x.Kind != yaml.ScalarNode || !strings.EqualFold(strings.TrimSpace(x.Value), "GEOIP,LAN,DIRECT") {
			continue
		}
		var local []*yaml.Node
		for _, ip := range localNetworks {
			kind := "IP-CIDR"
			if strings.Contains(ip, ":") {
				kind = "IP-CIDR6"
			}
			local = append(local, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: kind + "," + ip + ",DIRECT,no-resolve"})
		}
		rules.Content = slices.Replace(rules.Content, i, i+1, local...)
	}
	pos := len(rules.Content)
	for i, x := range rules.Content {
		if x.Kind != yaml.ScalarNode {
			return "", errTemplate
		}
		kind, _, _ := strings.Cut(strings.ToUpper(strings.TrimSpace(x.Value)), ",")
		if kind == "MATCH" || kind == "FINAL" {
			pos = i
			break
		}
	}
	rules.Content = slices.Insert(rules.Content, pos, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "RULE-SET," + providerTag + ",DIRECT,no-resolve"})
	data, e := yaml.Marshal(&doc)
	if e != nil {
		return "", errTemplate
	}
	return base64.StdEncoding.EncodeToString(data), nil
}
func singTemplate(src object, link string) (object, error) {
	raw, _ := json.Marshal(src)
	var doc object
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&doc) != nil || doc == nil {
		return nil, errTemplate
	}
	outs, ok := doc["outbounds"].([]any)
	if !ok {
		return nil, errTemplate
	}
	direct := ""
	for _, v := range outs {
		o, _ := v.(object)
		if o["type"] == "direct" {
			direct, _ = o["tag"].(string)
			if direct != "" {
				break
			}
		}
	}
	if direct == "" {
		return nil, errTemplate
	}
	route, _ := doc["route"].(object)
	if route == nil {
		if doc["route"] != nil {
			return nil, errTemplate
		}
		route = object{}
		doc["route"] = route
	}
	sets, _ := route["rule_set"].([]any)
	rules, _ := route["rules"].([]any)
	if sets == nil && route["rule_set"] != nil || rules == nil && route["rules"] != nil {
		return nil, errTemplate
	}
	for _, v := range sets {
		item, _ := v.(object)
		if item["tag"] == providerTag {
			return nil, errTemplate
		}
	}
	route["rule_set"] = append(sets, object{"tag": providerTag, "type": "remote", "url": link + "rules.json", "format": "source", "update_interval": "24h"})
	at := len(rules)
	for i, v := range rules {
		rule, _ := v.(object)
		if rule == nil {
			return nil, errTemplate
		}
		if rule["outbound"] != nil && (len(rule) == 1 || len(rule) == 2 && rule["action"] == "route") {
			at = i
			break
		}
	}
	route["rules"] = slices.Insert(rules, at, any(object{"rule_set": []string{providerTag}, "outbound": direct}))
	return doc, nil
}
func templateBody(f clientFormat, src object, link string) (object, error) {
	if f.Type == "SINGBOX" {
		base, _ := src["templateJson"].(object)
		doc, e := singTemplate(base, link)
		if e != nil {
			return nil, e
		}
		return object{"templateJson": doc}, nil
	}
	encoded, _ := src["encodedTemplateYaml"].(string)
	modified, e := yamlTemplate(encoded, link, f.Key == "clash")
	if e != nil {
		return nil, e
	}
	return object{"encodedTemplateYaml": modified}, nil
}
func buttonBlock(config object, link string) (object, error) {
	locales, _ := config["locales"].([]any)
	library, _ := config["svgLibrary"].(object)
	var icons []string
	for key := range library {
		icons = append(icons, key)
	}
	if len(icons) == 0 || len(locales) == 0 {
		return nil, errTemplate
	}
	slices.Sort(icons)
	icon := icons[0]
	for _, k := range []string{"Globe", "Link", "Route", "Settings"} {
		if library[k] != nil {
			icon = k
			break
		}
	}
	title, desc, text := object{}, object{}, object{}
	for _, v := range locales {
		l, ok := v.(string)
		if !ok {
			return nil, errTemplate
		}
		title[l] = "Direct routing"
		desc[l] = "Choose your app and import the routing profile."
		text[l] = "Install routing rules"
		if l == "ru" {
			title[l] = "Правила Direct"
			desc[l] = "Выберите приложение и добавьте правила прямого подключения."
			text[l] = "Установить правила маршрутизации"
		}
	}
	return object{"title": title, "description": desc, "svgIconKey": icon, "svgIconColor": "blue", "buttons": []any{object{"type": "external", "text": text, "link": link, "svgIconKey": icon}}}, nil
}

// Append a separate block. On rollback remove only unchanged blocks with our
// exact URL. Other installation instructions are owned by the operator.
func pageBlocks(config object, link, hash string, remove bool) (string, int, error) {
	platforms, _ := config["platforms"].(object)
	var block object
	if !remove {
		var err error
		block, err = buttonBlock(config, link)
		if err != nil {
			return "", 0, err
		}
		hash = digest(block)
	}
	n := 0
	for _, p := range platforms {
		platform, _ := p.(object)
		apps, _ := platform["apps"].([]any)
		for _, raw := range apps {
			app, _ := raw.(object)
			blocks, ok := app["blocks"].([]any)
			if !ok {
				return "", 0, errTemplate
			}
			for i := len(blocks) - 1; i >= 0; i-- {
				b, _ := blocks[i].(object)
				buttons, _ := b["buttons"].([]any)
				for _, v := range buttons {
					btn, _ := v.(object)
					if btn["link"] != link {
						continue
					}
					if !remove || digest(b) != hash {
						return "", 0, errDrift
					}
					blocks = slices.Delete(blocks, i, i+1)
					n++
					break
				}
			}
			if !remove {
				blocks = append(blocks, block)
				n++
			}
			app["blocks"] = blocks
		}
	}
	if !remove && n == 0 {
		return "", 0, fmt.Errorf("На странице нет приложений для установки кнопки.")
	}
	return hash, n, nil
}
