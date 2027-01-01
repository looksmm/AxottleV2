package flowtools

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2/internal/flowprobe"
	"github.com/looksmm/AxottleV2/internal/geoassets"
	"github.com/looksmm/AxottleV2/internal/xraycfg"
)

// Only the disposable Remnawave rehearsal supplies the one-time TLS
// certificate and token on stdin. The API endpoint is not configurable.
func TestRemnawaveIssuedProfiles(t *testing.T) {
	if os.Getenv("AXOTTLE_TEST_REMNAWAVE_LOOPBACK") != "1" {
		t.Skip("requires disposable Remnawave fixture")
	}
	var lab struct{ Cert, Token string }
	pool := x509.NewCertPool()
	if json.NewDecoder(io.LimitReader(os.Stdin, 64<<10)).Decode(&lab) != nil ||
		lab.Token == "" || !pool.AppendCertsFromPEM([]byte(lab.Cert)) {
		t.Fatal("invalid fixture")
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	defer tr.CloseIdleConnections()
	c := remnawaveClient{
		base: "https://127.0.0.1:18443", token: lab.Token,
		http: &http.Client{Timeout: 12 * time.Second, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	checkIssuedProfiles(t, &c)
}

// Use the real Host writer and compiler. Keep all account information and
// temporary key material in the isolated lab. Never print HTTP error bodies.
func checkIssuedProfiles(t *testing.T, c *remnawaveClient) {
	type obj = map[string]any
	ctx := t.Context()
	api := func(method, path string, data any) obj {
		t.Helper()
		var result obj
		if c.call(ctx, method, path, data, &result) != nil {
			t.Fatal("fixture request failed", method, strings.Split(path, "/")[1])
		}
		return result
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal("temporary key generation failed")
	}
	const name = "node.example.org"
	const path = "/lab"
	const basePort = 9443
	suffix := strings.ToLower(rand.Text()[:8])
	type wire struct{ network, security string }
	kinds := []wire{{"xhttp", "tls"}, {"raw", "reality"}, {"grpc", "tls"}, {"xhttp", "reality"}, {"raw", "tls"}, {"grpc", "reality"}, {"ws", "tls"}, {"xhttp", "none"}}
	cdn := flowconfig.NewYandexOrigin(suffix, "origin.example.org", "edge.example.org")
	var inbounds []obj
	for i, k := range kinds {
		tag := fmt.Sprintf("lab-%s-%d", suffix, i)
		alpn := "h2"
		settings := obj{"clients": []any{}, "decryption": "none"}
		stream := obj{"network": k.network, "security": k.security}
		if k.security == "none" {
			stream["xhttpSettings"] = cdn.Server()
			inbounds = append(inbounds, obj{"tag": tag, "port": flowconfig.YandexPort, "protocol": "vless", "listen": "127.0.0.1",
				"settings": settings, "streamSettings": stream})
			continue
		}
		switch k.network {
		case "raw":
			settings["flow"] = xraycfg.Vision
		case "xhttp":
			stream["xhttpSettings"] = obj{"host": name, "path": path, "mode": "auto"}
		case "grpc":
			stream["grpcSettings"] = obj{"serviceName": "Test"}
		case "ws":
			alpn = "http/1.1"
			stream["wsSettings"] = obj{"path": path, "host": name}
		}
		if k.security == "tls" {
			stream["tlsSettings"] = obj{"serverName": name, "minVersion": "1.2", "alpn": []string{alpn},
				"certificates": []obj{{"certificateFile": "/test/cert.pem", "keyFile": "/test/key.pem"}}}
		} else {
			stream["realitySettings"] = obj{"target": "127.0.0.1:8443", "serverNames": []string{name}, "shortIds": []string{"10203040"},
				"privateKey": base64.RawURLEncoding.EncodeToString(key.Bytes())}
		}
		inbounds = append(inbounds, obj{"tag": tag, "port": basePort + i, "protocol": "vless", "listen": "0.0.0.0",
			"settings": settings, "streamSettings": stream})
	}
	hy, err := hysteriaEntry("lab-hy-"+suffix, obj{"security": "tls"}, nodeMeta{Domain: name})
	if err != nil {
		t.Fatal(err)
	}
	inbounds = append(inbounds, hy)
	profile := api("POST", "/config-profiles", obj{"name": "Lab" + suffix, "config": obj{"inbounds": inbounds, "outbounds": []obj{{"protocol": "blackhole", "tag": "blocked"}}}})
	id := stringVal(profile["uuid"])
	var saved remnaConfigProfile
	if id == "" || c.call(ctx, "GET", "/config-profiles/"+id, nil, &saved) != nil || len(saved.Inbounds) != len(inbounds) {
		t.Fatal("missing lab inbounds")
	}
	var refs []string
	for _, in := range inbounds {
		iid := findInboundUUID(saved.Inbounds, stringVal(in["tag"]))
		if iid == "" {
			t.Fatal("missing lab binding")
		}
		refs = append(refs, iid)
	}
	squad := api("POST", "/internal-squads", obj{"name": "Lab" + suffix, "inbounds": refs})
	source := testInjectTemplate(t, suffix, clientTestPolicy())
	source["observatory"].(obj)["enableConcurrency"] = true
	template := api("POST", "/subscription-templates", obj{"name": "LAB-INJECT-" + suffix, "templateType": "XRAY_JSON"})
	tid := stringVal(template["uuid"])
	api("PATCH", "/subscription-templates", obj{"uuid": tid, "templateJson": source})
	settings := api("GET", "/subscription-settings", nil)
	rules := settings["responseRules"].(obj)
	agents := []string{"Happ", "INCY", "v2rayNG"}
	var first []any
	for _, a := range agents {
		first = append(first, obj{"name": "Local lab " + a, "enabled": true, "operator": "AND", "responseType": "XRAY_JSON",
			"conditions": []obj{{"headerName": "user-agent", "operator": "STARTS_WITH", "value": a, "caseSensitive": false}}})
	}
	for _, r := range sliceAny(rules["rules"]) {
		if !strings.HasPrefix(stringVal(r.(obj)["name"]), "Local lab ") {
			first = append(first, r)
		}
	}
	rules["rules"] = first
	api("PATCH", "/subscription-settings", obj{"uuid": settings["uuid"], "responseRules": rules})

	c.transport = flowconfig.XHTTP{Managed: true, KeepAlive: 30, Lifetime: "180-300"}
	add := func(remark string, n int) {
		i := max(n, 0) % len(kinds)
		k := kinds[i]
		p := hostUpsertParams{Remark: remark, Address: name, Port: basePort + i, Network: k.network, SNI: name,
			ProfileUUID: id, InboundUUID: refs[i], Fingerprint: "chrome"}
		switch k.network {
		case "ws":
			p.WSHost, p.Path = name, path
		case "xhttp":
			p.XHTTPTLS, p.Path, p.Fingerprint = k.security == "tls", path, "firefox"
			if k.security == "none" {
				p.CDN, p.Address, p.SNI, p.Port, p.Path = true, cdn.Address, cdn.Address, 443, cdn.Path
			}
		}
		if n < 0 {
			p.XrayJSONTemplateUUID = tid
		} else {
			p.IsHidden, p.VlessRouteID = true, 50000+n
		}
		if _, err := c.writeHost(ctx, "", p); err != nil {
			t.Fatal("creating lab Host", n, k)
		}
	}
	add("Lab "+suffix, -1)
	n := 0
	for i, group := range sliceAny(source["remnawave"].(obj)["injectHosts"]) {
		prefix := strings.ToLower(stringVal(group.(obj)["tagPrefix"]))
		for j := range []int{4, 16, 1, 4}[i] {
			add(fmt.Sprintf("%slab-%d", prefix, j), n)
			n++
		}
	}
	// A second standalone profile must survive conversion untouched.
	plain := api("POST", "/subscription-templates", obj{"name": "LAB-HY-" + suffix, "templateType": "XRAY_JSON"})
	plainID := stringVal(plain["uuid"])
	api("PATCH", "/subscription-templates", obj{"uuid": plainID, "templateJson": obj{
		"routing":   obj{"rules": []obj{{"ruleTag": "AXO-GEO-DEFAULT", "type": "field", "network": "tcp,udp", "outboundTag": "proxy"}}},
		"outbounds": []obj{{"tag": "direct", "protocol": "freedom"}}}})
	if _, err := c.writeHost(ctx, "", hostUpsertParams{Remark: "Lab HY " + suffix, Address: name, Port: 443, SNI: name,
		ProfileUUID: id, InboundUUID: refs[len(kinds)], Network: "hysteria", Hysteria: true, XrayJSONTemplateUUID: plainID}); err != nil {
		t.Fatal("creating Hysteria2 Host")
	}
	user := api("POST", "/users", obj{"username": "test_" + suffix, "hwidDeviceLimit": 0, "expireAt": time.Now().UTC().Add(time.Hour).Format(time.RFC3339), "activeInternalSquads": []any{squad["uuid"]}})
	uid, short := stringVal(user["vlessUuid"]), stringVal(user["shortUuid"])
	if len(uid) != 36 || short == "" || strings.Trim(short, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-") != "" {
		t.Fatal("missing lab identity")
	}
	read := func(ctx context.Context, path string, result any) error { return c.call(ctx, "GET", path, nil, result) }
	for _, agent := range agents {
		t.Run(agent, func(t *testing.T) {
			body := fetchLabSubscription(t, c, short, agent)
			docs, err := xraycfg.ReadProfiles(body)
			if err != nil || len(docs) != 2 || geoassets.CheckClientSelectors(docs[0]) != nil || geoassets.CheckClientSelectors(docs[1]) != nil {
				t.Fatal("expected two inline profiles", len(docs))
			}
			report := flowprobe.InspectDelivery(ctx, uid, docs, read)
			if !report.OK() || report.Matched != 26 || report.Legacy != 25 {
				t.Fatal("pinned Remnawave wire mismatch", report)
			}
			flat, count, err := xraycfg.FlatSubscription(body)
			if err != nil || count != 25 {
				t.Fatal("transformation failed", err, count)
			}
			modern, err := xraycfg.ReadProfiles(flat)
			if err != nil || len(modern) != 2 {
				t.Fatal("invalid modern profile")
			}
			after := flowprobe.InspectDelivery(ctx, uid, modern, read)
			if !after.OK() || after.Legacy != 0 || after.Matched != 26 {
				t.Fatal("transformed profile mismatch", after)
			}
			for _, doc := range docs {
				for _, r := range sliceAny(doc["outbounds"]) {
					o := r.(obj)
					if o["protocol"] == "vless" {
						s, err := xraycfg.Single("vless", o["settings"].(obj))
						if err != nil {
							t.Fatal("invalid single destination")
						}
						o["settings"] = s
					}
				}
			}
			if !reflect.DeepEqual(docs, modern) {
				t.Fatal("non-VLESS fields changed")
			}
			again, count, err := xraycfg.FlatSubscription(flat)
			if err != nil || count != 0 || !bytes.Equal(again, flat) {
				t.Fatal("unstable conversion")
			}
		})
	}
}

func fetchLabSubscription(t *testing.T, c *remnawaveClient, short, app string) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", c.base+"/api/sub/"+short, nil)
	if err != nil {
		t.Fatal("invalid lab URL")
	}
	req.Header.Set("User-Agent", app+"/1.0/android")
	req.Header.Set("X-Device-OS", "android")
	req.Header.Set("Accept", "*/*")
	res, err := c.http.Do(req)
	if err != nil {
		t.Fatal("lab subscription unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("routing") != "" || res.Header.Get("autorouting") != "" {
		t.Fatal("unexpected subscription headers", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, xraycfg.MaxSubscriptionBytes+1))
	if err != nil || len(raw) > xraycfg.MaxSubscriptionBytes {
		t.Fatal("invalid subscription length")
	}
	return raw
}
