package geoassets

import (
	"encoding/base64"
	"encoding/json"
	"gopkg.in/yaml.v3"
	"strings"
	"testing"
)

func TestClientsRenderTemplates(t *testing.T) {
	yamlSrc := `proxies:
proxy-groups:
  - name: Auto
    type: select
    proxies:
rules:
  - DOMAIN,test.example,REJECT
  - MATCH,Auto
rule-providers:
  existing:
    type: file
    path: './old.yaml'
`
	out, err := yamlTemplate(base64.StdEncoding.EncodeToString([]byte(yamlSrc)), "https://demo.com/routing/key/", false)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(out)
	var y object
	if e := yaml.Unmarshal(raw, &y); e != nil {
		t.Fatal(e)
	}
	if y["proxies"] != nil || len(y["rule-providers"].(object)) != 2 || y["proxy-groups"].([]any)[0].(object)["name"] != "Auto" {
		t.Fatal("overwrote proxy placeholders or providers")
	}
	rules := y["rules"].([]any)
	if len(rules) != 3 || rules[0] != "DOMAIN,test.example,REJECT" || rules[1] != "RULE-SET,axottle-direct,DIRECT,no-resolve" || rules[2] != "MATCH,Auto" {
		t.Fatal(rules)
	}
	if _, err = yamlTemplate(out, "https://demo.com/", false); err == nil {
		t.Fatal("duplicate provider")
	}
	sb := object{"outbounds": []any{object{"type": "direct", "tag": "bypass"}}, "route": object{"rules": []any{object{"action": "sniff"}, object{"outbound": "proxy"}}}}
	before := digest(sb)
	doc, e := singTemplate(sb, "https://demo.com/routing/key/")
	if e != nil || digest(sb) != before {
		t.Fatal("changed original", e)
	}
	list := doc["route"].(object)["rules"].([]any)
	if len(list) != 3 || list[1].(object)["outbound"] != "bypass" || list[2].(object)["outbound"] != "proxy" {
		t.Fatal(list)
	}
	if _, e = singTemplate(doc, "https://demo.com/"); e == nil {
		t.Fatal("duplicate rule-set")
	}
}
func TestClientsButtons(t *testing.T) {
	cfg := object{"svgLibrary": object{"Route": "icon"}, "locales": []any{"en", "ru"}, "platforms": object{"ios": object{"apps": []any{object{"name": "INCY", "blocks": []any{object{"title": "keep"}}}}}}}
	before := digest(cfg)
	link := "https://demo.com/routing/key/"
	hash, n, e := pageBlocks(cfg, link, "", false)
	if e != nil || n != 1 {
		t.Fatal(e)
	}
	if _, _, e = pageBlocks(cfg, link, "", false); e == nil {
		t.Fatal("added twice")
	}
	if _, _, e = pageBlocks(cfg, link, "different", true); e == nil {
		t.Fatal("overwrote manual changes")
	}
	if _, n, e = pageBlocks(cfg, link, hash, true); e != nil || n != 1 || digest(cfg) != before {
		t.Fatal("page not restored")
	}
}
func TestClientsOptions(t *testing.T) {
	opts := clientOptions{Origin: "https://demo.com", Clients: []string{"happ", "incy", "singbox"}}
	if opts.validate("demo.com") != nil || opts.validate("wrong.org") == nil {
		t.Fatal("invalid origin check")
	}
	for _, bad := range []string{"http://demo.com", "https://demo.com/x", "https://demo.com?x", "https://user@demo.com"} {
		opts.Origin = bad
		if opts.validate("demo.com") == nil {
			t.Fatal(bad)
		}
	}
	b := publication{Key: strings.Repeat("a", 32), Options: clientOptions{Origin: "https://demo.com", Clients: []string{"happ", "incy"}}}
	var html strings.Builder
	if e := installPage.Execute(&html, object{"Apps": b.install()}); e != nil || strings.Contains(html.String(), "#ZgotmplZ") || !strings.Contains(html.String(), "incy://autorouting/onadd/") {
		t.Fatal("deep link", e)
	}
	for _, f := range formats {
		raw, _ := json.Marshal(f.rule(&b, "happ://routing/onadd/value"))
		if strings.Contains(string(raw), "ignoreHostXrayJsonTemplate") || f.Key != "happ" && strings.Contains(string(raw), "happ://") {
			t.Fatal(f.Key)
		}
	}
}

func TestClientsSharedDefaults(t *testing.T) {
	opts := clientOptions{All: true, Origin: "https://preview.test", Clients: []string{"happ"}}
	if err := opts.normalizeDraft(); err != nil || opts.Origin != "" || !opts.Inline || !opts.has("incy") || !opts.has("stash") || len(opts.Clients) != 7 {
		t.Fatalf("invalid draft %v %v", opts, err)
	}
	opts.Sources = map[string]string{"happ": "a"}
	if opts.normalizeDraft() == nil {
		t.Fatal("unexpected template source")
	}
	src := object{"encodedTemplateYaml": base64.StdEncoding.EncodeToString([]byte("rules:\n  - MATCH,PROXY\n"))}
	for _, f := range formats {
		if f.Key != "clash" && f.Key != "stash" && f.Key != "mihomo" {
			continue
		}
		body, err := templateBody(f, src, "https://demo.com/")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.StdEncoding.DecodeString(str(body, "encodedTemplateYaml"))
		file := "rules.yaml"
		if f.Key == "clash" {
			file = "classic.yaml"
		}
		if err != nil || !strings.Contains(string(raw), "https://demo.com/"+file) {
			t.Fatal(f.Key, err)
		}
	}
}
