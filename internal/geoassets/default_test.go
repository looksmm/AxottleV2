package geoassets

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func testDefault() Policy {
	return Policy{Tag: "202612121847", Default: true, Strategy: "IPIfNonMatch",
		DirectDNS: "yandex", ProxyDNS: "cloudflare", FallbackDNS: "google",
		Domains: []string{"geosite:private", "domain:ru"}, IPs: []string{"geoip:ru"},
		ProxyDomains: []string{"special.ru"}, BlockIPs: []string{"192.0.2.0/24"}, Torrent: true}
}
func TestDefaultValidationAndHeader(t *testing.T) {
	p := testDefault()
	rel := &Release{Tag: p.Tag, IP: File{Codes: []string{"ru"}}, Site: File{Codes: []string{"private"}}}
	if err := p.Normalize(rel); err != nil || p.ProxyDomains[0] != "domain:special.ru" {
		t.Fatal(p, err)
	}
	for _, change := range []func(*Policy){
		func(q *Policy) { q.ProxyDomains = []string{"geosite:nope"} },
		func(q *Policy) { q.BlockIPs = []string{"geoip:nope"} },
		func(q *Policy) { q.DirectDNS = "https://invalid.invalid" },
		func(q *Policy) { q.Strategy = "never" },
		func(q *Policy) { q.ProxyDNS = q.FallbackDNS },
	} {
		q := p
		change(&q)
		if p.Equal(&q) || q.Normalize(rel) == nil {
			t.Error("bad policy accepted", q)
		}
	}
	b := publication{Policy: p, Tag: p.Tag, Profile: defaultProfile(), HeaderUpdated: 12345}
	data, err := base64.StdEncoding.DecodeString(b.incy())
	var v object
	if err != nil || json.Unmarshal(data, &v) != nil || v["DirectSites"] != nil || v["DirectIp"] != nil || v["LastUpdated"] != "12345" || v["DomesticDNSIP"] != "77.88.8.8" || !strings.HasSuffix(str(v, "Geositeurl"), "/geosite.dat") || !strings.HasSuffix(str(v, "Geoipurl"), "/geoip.dat") {
		t.Fatal(v, err)
	}
	if b.happ() != "happ://routing/onadd/"+b.incy() {
		t.Fatal("different profiles")
	}
}

func TestDefaultTemplateGuardAndRollback(t *testing.T) {
	ctx := t.Context()
	p := testDefault()
	var mu sync.Mutex
	docs := map[string]object{}
	hosts := []any{}
	owners := map[string]string{}
	for _, id := range []string{"aaaaaaaa", "bbbbbbbb"} {
		owners[id] = id
		hosts = append(hosts, object{"uuid": id, "xrayJsonTemplateUuid": id})
		docs[id] = object{"uuid": id, "name": "AXO-" + strings.ToUpper(id) + "-server", "templateType": "XRAY_JSON", "templateJson": object{
			"outbounds": []any{object{"protocol": "freedom", "tag": "direct"}, object{"protocol": "blackhole", "tag": "block"}},
			"dns":       object{}, "routing": object{"rules": []any{field("network", "tcp,udp", "outboundTag", "proxy")}},
		}}
	}
	before := digest(docs)
	var fail, shared bool
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := strings.TrimPrefix(r.URL.Path, "/api/")
		switch {
		case path == "hosts" && r.Method == "GET":
			list := hosts
			if shared {
				list = append(list, object{"uuid": "outside", "xrayJsonTemplateUuid": "aaaaaaaa"})
			}
			json.NewEncoder(w).Encode(object{"response": list})
		case strings.HasPrefix(path, tplPath+"/") && r.Method == "GET":
			json.NewEncoder(w).Encode(object{"response": docs[strings.TrimPrefix(path, tplPath+"/")]})
		case r.Method == "PATCH" && path == tplPath:
			var patch object
			if json.NewDecoder(r.Body).Decode(&patch) != nil || len(patch) != 2 {
				t.Error("payload")
				w.WriteHeader(400)
				return
			}
			id := str(patch, "uuid")
			if fail && id == "bbbbbbbb" {
				w.WriteHeader(500)
				return
			}
			docs[id]["templateJson"] = patch["templateJson"]
		default:
			t.Error("unexpected request", path)
			w.WriteHeader(404)
		}
	}))
	defer mock.Close()
	panel := remotePanel{base: mock.URL, token: "fixture"}
	set := func(a, b bool) { mu.Lock(); defer mu.Unlock(); shared, fail = a, b }
	state := func() string { mu.Lock(); defer mu.Unlock(); return digest(docs) }
	set(true, false)
	if _, err := panel.planTemplates(ctx, owners, p); err == nil {
		t.Fatal("foreign binding accepted")
	}
	set(false, true)
	plan, err := panel.planTemplates(ctx, owners, p)
	if err != nil || len(plan) != 2 {
		t.Fatal(err)
	}
	if applyTemplates(ctx, plan) == nil || before != state() {
		t.Fatal("partial update left behind")
	}
	set(false, false)
	if err = applyTemplates(ctx, plan); err != nil || state() == before {
		t.Fatal(err)
	}
	again, err := panel.planTemplates(ctx, owners, p)
	if err != nil || len(again) != 2 {
		t.Fatal(err)
	}
	for _, u := range again {
		if digest(u.before) != digest(u.after) {
			t.Fatal("repeated update")
		}
	}
	mu.Lock()
	docs["aaaaaaaa"]["templateJson"].(object)["manual"] = true
	mu.Unlock()
	concurrent := state()
	if applyTemplates(ctx, plan) == nil || state() != concurrent {
		t.Fatal("overwrote concurrent edit")
	}
}

func TestDefaultOrderAndStrategyChanges(t *testing.T) {
	p := testDefault()
	p.ProxyDomains = []string{"domain:proxy.ru"}
	p.BlockDomains = []string{"domain:block.ru"}
	ai := object{"type": "field", "ruleTag": "AXO-CLIENT-AI", "domain": []any{"domain:ai.ru"}, "balancerTag": "axo-ai"}
	rt := object{"rules": []any{
		field("protocol", []any{"bittorrent"}, "outboundTag", "direct"),
		field("inboundTag", []any{"axo-reserve-in"}, "balancerTag", "axo-reserve"),
		ai, field("network", "tcp,udp", "balancerTag", "axo-primary")}}
	out := object{"tag": "direct", "protocol": "freedom"}
	doc := object{"dns": object{}, "routing": rt, "outbounds": []any{out}}
	p.ConfigureXray(doc, true)
	first := digest(doc)
	tags := []string{}
	for _, raw := range rt["rules"].([]any) {
		rule := raw.(object)
		tags = append(tags, str(rule, "ruleTag"))
		switch rule["ruleTag"] {
		case "AXO-GEO-BLOCK-DOMAIN":
			if rule["outboundTag"] != "axo-block" {
				t.Fatal(rule)
			}
		case "AXO-GEO-PROXY-DOMAIN":
			if rule["balancerTag"] != "axo-primary" {
				t.Fatal(rule)
			}
		case "AXO-GEO-DEFAULT":
			if rule["ip"] != nil || rule["network"] != "tcp,udp" || rule["balancerTag"] != "axo-primary" {
				t.Fatal(rule)
			}
		}
	}
	if !strings.Contains(strings.Join(tags, ","), "AXO-GEO-DNS-DIRECT,AXO-GEO-DNS-PROXY,AXO-GEO-DNS-OUT,AXO-GEO-BLOCK-DOMAIN,AXO-GEO-BLOCK-IP,AXO-CLIENT-AI,AXO-GEO-PROXY-DOMAIN,AXO-GEO-DOMAINS,AXO-GEO-IPS,AXO-GEO-IPV6-BLOCK,AXO-GEO-BT,AXO-GEO-DEFAULT") {
		t.Fatal(tags)
	}
	p.ConfigureXray(doc, true)
	if first != digest(doc) {
		t.Fatal("not idempotent")
	}
	p.Strategy = "AsIs"
	p.Torrent = false
	p.Domains = nil
	p.ConfigureXray(doc, true)
	data, _ := json.Marshal(doc)
	for _, unwanted := range []string{"axo-geo-fallback", "axo-geo-unresolved", "local-dns", "bittorrent", "AXO-GEO-DOMAINS", "https://common.dot.dns.yandex.net"} {
		if strings.Contains(string(data), unwanted) {
			t.Fatal("stale setting", unwanted)
		}
	}
}
