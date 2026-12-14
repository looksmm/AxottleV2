package geoassets

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestGeoCatalog(t *testing.T) {
	var data []byte
	for _, name := range []string{"RU", "PRIVATE", "category-!ir", "ru"} {
		entry := append([]byte{10, byte(len(name))}, name...)
		// A large nested record exercises skipping beyond the read buffer.
		entry = binary.AppendUvarint(append(entry, 18), 75000)
		entry = append(entry, make([]byte, 75000)...)
		data = binary.AppendUvarint(append(data, 10), uint64(len(entry)))
		data = append(data, entry...)
	}
	f := File{Name: "geoip.dat", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	if err := f.verify(bytes.NewReader(data)); err != nil || !slices.Equal(f.Codes, []string{"category-!ir", "private", "ru"}) {
		t.Fatal(err, f.Codes)
	}
	f.Size++
	if f.verify(bytes.NewReader(data)) == nil {
		t.Fatal("size mismatch")
	}
	f.Size--
	data[len(data)-1]++
	if f.verify(bytes.NewReader(data)) == nil {
		t.Fatal("checksum mismatch")
	}
	for _, bad := range [][]byte{nil, {10, 3, 10, 5, 'u'}, {10, 3, 10, 1, ':'}, data[:len(data)-1]} {
		if _, err := codesFrom(bytes.NewReader(bad)); err == nil {
			t.Fatal("accepted malformed file")
		}
	}
}

func TestGeoRulesAndHeader(t *testing.T) {
	rel := &Release{Tag: "202610071030", Site: File{URL: "https://example.org/geosite.dat", Codes: []string{"private", "category-ru", "ru-available-only-inside"}}, IP: File{URL: "https://example.org/geoip.dat", Codes: []string{"private", "ru"}}}
	p := Policy{Domains: []string{"geosite:private"}, IPs: []string{"geoip:private"}, Torrent: true}
	p.Tag = rel.Tag
	p.Domains = append(p.Domains, "  Example.Org. ", "domain:example.org", ".рф", "full:cdn.example.org")
	p.IPs = append(p.IPs, "192.0.2.0/24", "2001:DB8::1")
	if err := p.Normalize(rel); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Domains, []string{"geosite:private", "domain:example.org", "domain:xn--p1ai", "full:cdn.example.org"}) || !slices.Equal(p.IPs, []string{"geoip:private", "192.0.2.0/24", "2001:db8::1"}) {
		t.Fatal(p)
	}
	payload, ok := strings.CutPrefix(p.header(rel, defaultProfile()), "happ://routing/onadd/")
	raw, err := base64.StdEncoding.DecodeString(payload)
	var h struct {
		Geositeurl, Geoipurl  string
		DirectSites, DirectIp []string
		GlobalProxy           string
	}
	if !ok || err != nil || json.Unmarshal(raw, &h) != nil || h.GlobalProxy != "true" || h.Geositeurl != rel.Site.URL || h.Geoipurl != rel.IP.URL || !slices.Equal(h.DirectSites, p.Domains) || !slices.Equal(h.DirectIp, p.IPs) {
		t.Fatal(string(raw), err)
	}
	if !p.Torrent || len(p.Rules()) != 3 || len((Policy{Torrent: true}).Rules()) != 1 || len((Policy{}).Rules()) != 0 {
		t.Fatal("extra rule")
	}
	p.Torrent = false
	if len(p.Rules()) != 2 || p.header(rel, defaultProfile()) != "happ://routing/onadd/"+payload {
		t.Fatal("BitTorrent should affect only the Xray protocol rule")
	}
	for _, bad := range []string{"geoip:ru", "geosite:unknown", "example.org:43", "https://example.org", "192.0.2.1", "regexp:.*", "domain:", "*.example.org", "in valid"} {
		if _, err := normalize(bad, true, rel); err == nil {
			t.Fatal(bad)
		}
	}
	for _, bad := range []string{"geosite:private", "geoip:unknown", "0.0.0.0/0", "::/0", "192.0.2.1/24", "fe80::1%1", "domain:example.org"} {
		if _, err := normalize(bad, false, rel); err == nil {
			t.Fatal(bad)
		}
	}
}
func TestGeoSourceAndPermissions(t *testing.T) {
	if _, err := Check(t.Context(), "../../other"); err == nil {
		t.Fatal("unexpected external source")
	}
	for _, url := range []string{"http://github.com/x", "https://github.com.attacker.invalid", "https://user@github.com", "https://localhost"} {
		req, _ := http.NewRequest("GET", url, nil)
		if upstream.CheckRedirect(req, nil) == nil {
			t.Fatal(url)
		}
	}
	for _, method := range []string{"POST", "PUT", "GET"} {
		w := httptest.NewRecorder()
		Serve(w, httptest.NewRequest(method, "/", nil), nil, "p", "a", "direct", func(k string) bool { return method != "GET" && k == "geo_assets.view" }, nil)
		if w.Code != 403 {
			t.Fatal(method, w.Code)
		}
	}
}

func TestGeoProfileIndependentOfFlowAndRevision(t *testing.T) {
	policy := Policy{Tag: "202610071030", IPs: []string{"geoip:private"}}
	saved := state{Version: 6, Profile: legacyProfile(), Policy: policy}
	// A flow-119 publication predates the Profile field.
	published := publication{Version: 5, Tag: policy.Tag, Policy: policy, Options: clientOptions{Clients: []string{"happ", "incy"}}}
	if !published.current(saved) || published.happ() != policy.header(published.release(), legacyProfile()) {
		t.Fatal("legacy profile changed on upgrade")
	}
	saved.Profile = defaultProfile()
	if published.current(saved) || saved.Profile.Strategy != "IPIfNonMatch" || saved.Profile.Name != "Direct" {
		t.Fatal("new profile was ignored")
	}
	published.Profile = saved.Profile
	if !published.current(saved) {
		t.Fatal("stale after successful sync")
	}
	published.Policy.Tag = "202612121847"
	if published.current(saved) {
		t.Fatal("different pinned release ignored")
	}
	published.Options.Updates = true
	if !published.current(saved) {
		t.Fatal("automatic file update reported as draft")
	}
	published.NextIncy = "unconfirmed"
	if published.current(saved) {
		t.Fatal("unconfirmed update shown as synced")
	}
	raw, _ := json.Marshal(directDocument{Policy: policy, Profile: saved.Profile})
	var flow Policy
	if json.Unmarshal(raw, &flow) != nil || !policy.Equal(&flow) {
		t.Fatal("client preferences changed Flow snapshots")
	}
}

func TestGeoClientEditor(t *testing.T) {
	for _, s := range []string{"client-updates", "Геобазы · Runet Freedom", "Профили нод", "Управление выдачей", "Страница установки", "Заголовок Happ для ручной настройки", "Правила Xray · Direct", "Проверить выдачу клиенту", "name=\"flow\"", "active.version !== data.version"} {
		if bytes.Contains(editor, []byte(s)) {
			t.Error("removed control still shipped", s)
		}
	}
	for _, s := range []string{"Добавить .ru, .su и .рф", "domain-strategy", "IPIfNonMatch", "Сохранить и обновить"} {
		if !bytes.Contains(editor, []byte(s)) {
			t.Error("client profile control missing", s)
		}
	}
}

func TestGeoRegionalRulesAreOptIn(t *testing.T) {
	p := Recommended()
	if !slices.Equal(p.Domains, localNames) || !slices.Equal(p.IPs, localNetworks) {
		t.Fatal("unexpected public Direct destinations", p)
	}
	rel := &Release{Tag: "202612121847", Site: File{Codes: []string{"private", "category-ru"}}, IP: File{Codes: []string{"private", "ru"}}}
	p.Tag = rel.Tag
	p.Domains = append(p.Domains, "geosite:category-ru", "domain:ru")
	p.IPs = append(p.IPs, "geoip:ru")
	if err := p.Normalize(rel); err != nil || len(p.Domains) != len(localNames)+2 || len(p.IPs) != len(localNetworks)+1 {
		t.Fatal("explicit project policy rejected", p, err)
	}
}
