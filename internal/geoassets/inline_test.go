package geoassets

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

func TestInlineDefault(t *testing.T) {
	p := testDefault()
	p.Tag = InlineTag
	rec := Recommended()
	p.Domains = append(rec.Domains, RussianZones, "cdn.example")
	p.IPs = rec.IPs
	rel := &Release{Tag: InlineTag}
	if e := p.Normalize(rel); e != nil {
		t.Fatal(e)
	}
	if p.header(rel, defaultProfile()) != "" {
		t.Fatal("client still receives a routing header")
	}
	for _, bad := range []string{"geosite:ru", "EXT:custom.dat:CN", "regexp:.*"} {
		q := p
		q.BlockDomains = []string{bad}
		if q.Normalize(rel) == nil {
			t.Error("unsafe rule", bad)
		}
	}
	match := regexp.MustCompile(strings.TrimPrefix(RussianZones, "regexp:"))
	for name, want := range map[string]bool{"a.ru": true, "b.EXAMPLE.SU.": true, "test.xn--p1ai": true, "notru": false, "ru.com": false, "x.ru.com": false, "a.su.net": false, "a.ruX": false} {
		if match.MatchString(name) != want {
			t.Error(name)
		}
	}
	doc := object{"outbounds": []any{object{"tag": "direct"}}, "dns": object{}, "routing": object{"rules": []any{
		field("ip", []any{"geoip:private"}, "outboundTag", "direct"),
		field("domain", []any{"geosite:private"}, "outboundTag", "direct"),
		field("network", "tcp,udp", "outboundTag", "proxy")}}}
	p.ConfigureXray(doc, false)
	raw, _ := json.Marshal(doc)
	if err := CheckClientSelectors(doc); err != nil || strings.Count(string(raw), "ru|su|xn--p1ai") != 2 || strings.Count(string(raw), "local-dns") != 2 {
		t.Fatal(err, string(raw))
	}
	for _, values := range []any{[]string{"geoip:ru"}, []any{"GeoSite:RU"}, object{"domain": []any{"ext:db.dat:tag"}}} {
		if CheckClientSelectors(values) == nil {
			t.Error(values)
		}
	}
	files, e := compileProviders(t.Context(), state{Policy: p, Release: rel})
	if e != nil || files.Regex != 0 || files.ClashIssue != "" {
		t.Fatal(e)
	}
	for _, suffix := range []string{"ru", "su", "xn--p1ai", "cdn.example"} {
		if !strings.Contains(string(files.Clash), "DOMAIN-SUFFIX,"+suffix+"\"") || !strings.Contains(string(files.Sing), "\""+suffix+"\"") {
			t.Error(suffix)
		}
	}
}
func TestNativeLANWithoutFiles(t *testing.T) {
	src := base64.StdEncoding.EncodeToString([]byte("rules:\n  - GEOIP,LAN,DIRECT\n  - MATCH,PROXY\n"))
	encoded, err := yamlTemplate(src, "https://rules.example/", false)
	raw, _ := base64.StdEncoding.DecodeString(encoded)
	if err != nil || strings.Contains(string(raw), "GEOIP") || !strings.Contains(string(raw), "IP-CIDR6,fc00::/7,DIRECT") || !strings.Contains(string(raw), "IP-CIDR,192.168.0.0/16,DIRECT") {
		t.Fatal(err, string(raw))
	}
}
