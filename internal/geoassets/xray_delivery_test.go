package geoassets

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	testUUID      = "10000000-0000-4000-8000-000000000001"
	issuedRouting = `{"rules":[{"ruleTag":"AXO-GEO-IPS","type":"field","ip":["10.0.0.0/8"],"outboundTag":"direct"}]}`
	issuedJSON    = `{"remarks":"Mobile","routing":` + issuedRouting + `,"outbounds":[
		{"tag":"proxy","protocol":"vless","settings":{"address":"entry.example.org","port":9443,"id":"` + testUUID + `","encryption":"none","flow":"xtls-rprx-vision"},
		 "streamSettings":{"network":"raw","security":"tls","tlsSettings":{"fingerprint":"chrome","serverName":"entry.example.org","alpn":["h2"]}}},
		{"tag":"direct","protocol":"freedom"}]}`
)

func testIssuedAPI(t *testing.T, w http.ResponseWriter, path string) {
	t.Helper()
	switch path {
	case "/api/users/by-username/test":
		fmt.Fprint(w, `{"response":{"status":"ACTIVE","vlessUuid":"`+testUUID+`","subscriptionUrl":"https://subscription.example/sub/private"}}`)
	case "/api/hosts":
		fmt.Fprint(w, `{"response":[{"uuid":"`+testUUID+`","inbound":{"configProfileUuid":"`+testUUID+`","configProfileInboundUuid":"`+testUUID+`"},
		"remark":"Mobile","address":"entry.example.org","securityLayer":"DEFAULT","port":9443,"xrayJsonTemplateUuid":"`+testUUID+`"}]}`)
	case "/api/subscription-templates/" + testUUID:
		fmt.Fprint(w, `{"response":{"uuid":"`+testUUID+`","templateType":"XRAY_JSON","templateJson":{"routing":`+issuedRouting+`,"outbounds":[{"tag":"direct","protocol":"freedom"}]}}}`)
	case "/api/config-profiles/" + testUUID:
		fmt.Fprint(w, `{"response":{"uuid":"`+testUUID+`","inbounds":[{"uuid":"`+testUUID+`","tag":"in"}],"config":{"inbounds":[{"tag":"in","port":9443,"protocol":"vless",
		"settings":{"decryption":"none"},"streamSettings":{"network":"raw","security":"tls","tlsSettings":{"serverName":"entry.example.org","alpn":["h2"]}}}]}}}`)
	default:
		t.Errorf("unexpected API operation")
	}
}

func TestIssuedInlineVerification(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer internal-only" {
			t.Error("wrong API access")
		}
		testIssuedAPI(t, w, r.URL.Path)
	}))
	defer api.Close()
	p := remotePanel{base: api.URL, token: "internal-only"}
	t.Run("try a local copy without changing the observation", func(t *testing.T) {
		start := strings.Index(issuedJSON, `"settings"`)
		end := strings.Index(issuedJSON, `"streamSettings"`)
		for _, ok := range []bool{true, false} {
			key := ""
			if !ok {
				key = `"unsupported":true,`
			}
			data := []byte(issuedJSON[:start] + `"settings":{` + key + `"vnext":[{"address":"entry.example.org","port":9443,"users":[{"id":"` + testUUID + `","encryption":"none","flow":"xtls-rprx-vision"}]}]},` + issuedJSON[end:])
			out := probeResult{}
			p.checkIssuedProfiles(t.Context(), &out, object{"status": "ACTIVE", "vlessUuid": testUUID}, true, nil, data)
			if !out.Matched || out.Delivery.Legacy != 1 || out.Delivery.FlatCopy == nil || *out.Delivery.FlatCopy != ok || !strings.Contains(string(data), "vnext") {
				t.Fatal("wrong compatibility status")
			}
		}
	})
	for _, tc := range []struct {
		name, body string
		header     http.Header
		want       bool
	}{
		{"single", issuedJSON, nil, true},
		{"list", "[" + issuedJSON + "]", nil, true},
		{"duplicate", "[" + issuedJSON + "," + issuedJSON + "]", nil, false},
		{"duplicate key", strings.Replace(issuedJSON, `"port":9443`, `"port":443,"Port":9443`, 1), nil, false},
		{"one bad", "[" + issuedJSON + ",{}]", nil, false},
		{"marker", "AXO-GEO-DOMAINS", nil, false},
		{"html", "<html>AXO-GEO-DEFAULT</html>", nil, false},
		{"selector", strings.Replace(issuedJSON, "10.0.0.0/8", "geoip:ru", 1), nil, false},
		{"dns file", strings.Replace(issuedJSON, `"remarks"`, `"dns":{"servers":["ext:local.dat:data"]},"remarks"`, 1), nil, false},
		{"external header", issuedJSON, http.Header{"Routing": {"hidden"}}, false},
		{"dependency header", issuedJSON, http.Header{"Link": {"https://example.org/GeoSite.dat"}}, false},
		{"selector header", issuedJSON, http.Header{"X-List": {"ext:hosts.dat:test"}}, false},
		{"port", strings.Replace(issuedJSON, "9443", "8443", 1), nil, false},
		{"routing", strings.Replace(issuedJSON, "10.0.0.0/8", "10.0.0.0/24", 1), nil, false},
		{"unbound", strings.Replace(issuedJSON, "Mobile", "other", 1), nil, false},
		{"too large", issuedJSON + strings.Repeat(" ", 8<<20), nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			client := &http.Client{Transport: probeTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls != 1 || r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Hwid") != "" || r.URL.Host != "subscription.example" {
					t.Fatal("subscription access escaped explicit verification")
				}
				return &http.Response{StatusCode: 200, Header: tc.header, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}
			v, err := p.probe(t.Context(), "test", "ios", "", client)
			if err != nil || v.Matched != tc.want || calls != 1 {
				t.Fatalf("matched=%v, error=%v", v, err)
			}
			data, _ := json.Marshal(v)
			for _, private := range []string{"private", "entry.example", "subscription.example", "internal-only", testUUID, "Mobile"} {
				if strings.Contains(string(data), private) {
					t.Fatal("sensitive source data returned")
				}
			}
		})
	}
}

func TestNoSubscriptionRequestForInactiveAccount(t *testing.T) {
	for _, status := range []string{
		`"status":"EXPIRED"`, `"status":"DISABLED"`,
		`"status":"ACTIVE","expireAt":"2020-03-01T00:00:00Z"`,
		`"status":"ACTIVE","expireAt":"invalid"`,
	} {
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/users/by-username/test" {
				t.Error("unexpected read")
			}
			fmt.Fprint(w, `{"response":{`+status+`,"subscriptionUrl":"https://subscription.example/sub/private"}}`)
		}))
		p := remotePanel{base: api.URL, token: "unused"}
		v, err := p.probe(t.Context(), "test", "android", "", &http.Client{Transport: probeTransport(func(r *http.Request) (*http.Response, error) {
			t.Fatal("inactive account contacted subscription service")
			return nil, nil
		})})
		api.Close()
		if err != nil || v.HTTP != 0 || v.Matched || v.Delivery == nil || v.Delivery.Issue != "account" {
			t.Fatalf("inactive verdict %v %v", v, err)
		}
	}
}

func TestInlineDNSHostKeys(t *testing.T) {
	for _, name := range []string{"geosite:test", "EXT:test.dat:group", "ext-domain:site.dat:local"} {
		if CheckClientSelectors(object{"dns": object{"hosts": object{name: "0.0.0.0"}}}) == nil {
			t.Fatal("external selector in DNS host key accepted")
		}
	}
}
