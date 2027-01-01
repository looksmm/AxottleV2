package subpage

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2/internal/remnapage"
	"github.com/looksmm/AxottleV2/internal/subpage/horizon"
)

type inspectTransport func(*http.Request) (*http.Response, error)

func (f inspectTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDeliveryReadOnly(t *testing.T) {
	s := Server{Project: "p", Connection: "c", Domain: "sub.example.org", Prefix: "sub", CheckOnly: true, ProbeUser: "fixture"}
	if !s.valid() {
		t.Fatal("SSH should not be required")
	}
	for _, op := range []string{"check", "install", "update", "move", "rollback"} {
		if _, e := s.run(t.Context(), op, "revision", s.Domain, func(context.Context, bool, string) (remoteState, error) {
			t.Fatal("SSH not permitted")
			return remoteState{}, nil
		}); e == nil {
			t.Fatal("accepted management request")
		}
	}
	for _, domain := range []string{"127.0.0.1", "https://sub.example.org", "localhost", "sub.example.org:443", "sub.example.org/user", "user@sub.example.org"} {
		invalid := s
		invalid.Domain = domain
		if invalid.valid() {
			t.Fatal("invalid inventory host")
		}
	}
	for _, name := range []string{"..", "name/key", "name?query"} {
		invalid := s
		invalid.ProbeUser = name
		if invalid.valid() {
			t.Fatal("invalid account")
		}
	}
}

func TestDeliveryInspect(t *testing.T) {
	const squad = "11111111-1111-1111-1111-111111111111"
	const partner = "partner.example.org"
	inventory := Server{Project: "project", Connection: "c", Domain: "sub.example.org", Prefix: "sub", CheckOnly: true, ProbeUser: "main", PartnerProbes: &map[string]string{partner: "partner"}}
	c := remnapage.Client{Base: "https://api.example.org", Token: "fixture"}
	oldPublic, oldAPI := publicCheck.Transport, http.DefaultTransport
	t.Cleanup(func() { publicCheck.Transport = oldPublic; http.DefaultTransport = oldAPI })
	source, stage := "", "ACTIVE"
	probes, lookups := 0, 0
	http.DefaultTransport = inspectTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.example.org" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatal("unexpected authenticated request")
		}
		w := httptest.NewRecorder()
		var body any
		switch r.URL.Path {
		case "/api/subscription-page-configs":
			body = map[string]any{"configs": []remnapage.Page{}}
		case "/api/system/metadata":
			body = map[string]any{"version": "3.4.11"}
		case "/api/external-squads":
			body = map[string]any{"externalSquads": []map[string]any{{"uuid": squad}}}
		case "/api/subscription-settings":
			body = map[string]any{"isShowCustomRemarks": true, "customRemarks": map[string][]string{"expiredUsers": {"Expired"}, "limitedUsers": {"Limit"}, "disabledUsers": {"Disabled"}}}
		case "/api/users/by-username/main", "/api/users/by-username/partner":
			lookups++
			name := strings.TrimPrefix(r.URL.Path, "/api/users/by-username/")
			if (name == "main") != (source == "") {
				t.Fatal("wrong probe account")
			}
			body = map[string]any{"username": name, "externalSquadUuid": source, "status": stage, "subscriptionUrl": "https://sub.example.org/sub/probeid", "shortUuid": "probeid", "hwidDeviceLimit": 0}
		default:
			t.Fatal("unexpected endpoint")
		}
		json.NewEncoder(w).Encode(map[string]any{"response": body})
		return w.Result(), nil
	})
	publicCheck.Transport = inspectTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.Scheme != "https" || r.URL.RawQuery != "" {
			t.Fatal("credentials in public request")
		}
		w := httptest.NewRecorder()
		if r.Method == "HEAD" && r.URL.Path == "/" {
			w.WriteHeader(204)
		} else {
			if r.Method != "GET" || r.URL.Host+r.URL.Path != "sub.example.org/sub/probeid" && r.URL.Host+r.URL.Path != "partner.example.org/probeid" {
				t.Fatal("untrusted public URL")
			}
			probes++
			switch r.Header.Get("Accept") {
			case "text/html":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				if r.URL.Host == partner {
					fmt.Fprintf(w, `<html><script id="account-data">{"Status":%q}</script></html>`, stage)
				} else {
					user := fmt.Sprintf(`{"response":{"isFound":true,"user":{"shortUuid":"probeid","userStatus":%q}}}`, stage)
					fmt.Fprintf(w, `<html><div data-panel="%s"></div></html>`, base64.StdEncoding.EncodeToString([]byte(user)))
				}
			default:
				address := "0.0.0.0:1"
				if stage == "ACTIVE" {
					address = "edge.example.org:443"
				}
				msg := map[string]string{"EXPIRED": "Expired", "LIMITED": "Limit", "DISABLED": "Disabled"}[stage]
				raw := fmt.Sprintf("vless://test@%s#%s", address, msg)
				io.WriteString(w, base64.StdEncoding.EncodeToString([]byte(raw)))
			}
		}
		response := w.Result()
		response.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{NotAfter: time.Now().Add(time.Hour)}}}
		return response, nil
	})
	for _, p := range []string{"", partner} {
		var verified *bool
		if p != "" {
			ok := true
			verified = &ok
			source = squad
		}
		for _, status := range []string{"ACTIVE", "EXPIRED", "ACTIVE", "LIMITED", "DISABLED"} {
			stage = status
			d := inventory.Inspect(t.Context(), c, p, source, "", verified, true)
			want := "remarks"
			if status == "ACTIVE" {
				want = "endpoints"
			}
			if d.Status != stage || d.Certificate == nil || d.Public == nil || d.Public.Client != want || d.Public.Browser != "matched" || p != "" && (d.Direct == nil || *d.Direct != *d.Public) {
				t.Fatalf("missing check for %s", status)
			}
			output, _ := json.Marshal(d)
			if strings.Contains(string(output), "probeid") || strings.Contains(string(output), "edge.example.org") || strings.Contains(string(output), squad) {
				t.Fatal("subscriber data exposed")
			}
		}
	}
	if probes != 30 || lookups != 10 {
		t.Fatal("extra or missing probes")
	}
	for _, allow := range []bool{false, true} {
		ok := !allow
		d := inventory.Inspect(t.Context(), c, partner, squad, "", &ok, allow)
		if d.Public != nil || probes != 30 || lookups != 10 {
			t.Fatal("unverified account used")
		}
	}
}

func TestDeliveryNoRedirectOrInternalHeaders(t *testing.T) {
	old := publicCheck.Transport
	t.Cleanup(func() { publicCheck.Transport = old })
	for _, kind := range []string{"redirect", "headers"} {
		publicCheck.Transport = inspectTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "public.example.org" {
				t.Fatal("redirect followed")
			}
			w := httptest.NewRecorder()
			if kind == "redirect" {
				w.Header().Set("Location", "https://other.example.org/sub")
				w.WriteHeader(302)
			} else {
				w.Header().Set("Profile-Web-Page-Url", "http://page:3010/sub")
			}
			return w.Result(), nil
		})
		if value := publicResponse(t.Context(), "https://public.example.org/sub", "GET", "Happ", &Inspection{}); value != kind {
			t.Fatalf("expected %s, got %s", kind, value)
		}
	}
}

func TestDeliveryClientFormats(t *testing.T) {
	for input, want := range map[string]string{
		horizon.FranchisePage(horizon.Subscriber{Cabinet: true, Theme: "orbit", Status: "EXPIRED"}): "matched",
		"<html>existing site</html>":                                             "html",
		`<script id="account-data">{"Status":"ACTIVE"}</script>`:                 "mismatch",
		`<script id="account-data">{"Status":"EXPIRED","Preview":true}</script>`: "mismatch",
		`<div data-panel="` + base64.StdEncoding.EncodeToString([]byte(`{"response":{"isFound":true,"user":{"shortUuid":"wrong","userStatus":"EXPIRED"}}}`)) + `"></div>`: "mismatch",
	} {
		if got := browserContent(input, "/sub/probeid", "EXPIRED"); got != want {
			t.Fatalf("invalid browser result %s", got)
		}
	}
	const msg = `{"remarks":"Expired","outbounds":[{"settings":{"vnext":[{"address":"0.0.0.0","port":1}]}}]}`
	for input, want := range map[string]string{
		msg: "remarks", "[" + msg + "]": "remarks", "[{}, " + msg + "]": "unknown",
		"vless://test@0.0.0.0:1#Expired":                                         "remarks",
		"vless://test@0.0.0.0:1#Other":                                           "placeholder",
		"vless://test@0.0.0.0:1#Expired\nvless://test@edge.example.org:443#Live": "endpoints",
		"<html>proxy error</html>":                                               "unknown", "{}": "unknown",
	} {
		if value := clientContent([]byte(input), "EXPIRED", []string{"Expired"}); value != want {
			t.Fatalf("unexpected result %s", value)
		}
	}
}

func TestDeliveryWholeProfile(t *testing.T) {
	const (
		edge     = "vless://test@edge.example.org:443#Live"
		msg      = "vless://test@0.0.0.0:1#Expired"
		jsonEdge = `{"outbounds":[{"settings":{"vnext":[{"address":"edge.example.org","port":443}]}}]}`
		jsonMsg  = `{"remarks":"Expired","outbounds":[{"settings":{"vnext":[{"address":"0.0.0.0","port":1}]}}]}`
	)
	for _, input := range []string{
		edge + "\n" + msg, msg + "\n" + edge, "unrecognized\n" + edge, edge + "\nunrecognized",
		"[" + jsonEdge + "," + jsonMsg + "]", "[" + jsonMsg + "," + jsonEdge + "]",
		"[{}, " + jsonEdge + "]", "[" + jsonEdge + ", {}]",
	} {
		for _, raw := range []string{input, base64.StdEncoding.EncodeToString([]byte(input))} {
			// A partial list cannot confirm active delivery. For an inactive
			// account a single endpoint is enough to report the mismatch.
			for _, status := range []string{"ACTIVE", "EXPIRED", "DISABLED", "LIMITED"} {
				want := "endpoints"
				if status == "ACTIVE" {
					want = "unknown"
				}
				if got := clientContent([]byte(raw), status, nil); got != want {
					t.Errorf("%s mixed result = %s, want %s", status, got, want)
				}
			}
		}
	}
	for _, input := range []string{
		"vless://test@edge.example.org:0", "vless://test@edge.example.org:65536",
		"vless://test@0.0.0.0:443", strings.Replace(jsonEdge, "443", "99999", 1),
	} {
		if got := clientContent([]byte(input), "ACTIVE", nil); got != "unknown" {
			t.Errorf("invalid endpoint classified as %s", got)
		}
	}
}

func TestDeliveryRemnawaveClientFormats(t *testing.T) {
	const (
		notice     = "vless://test@0.0.0.0:1#Expired"
		jsonNotice = `{"remarks":"Expired","outbounds":[{"protocol":"vless","settings":{"vnext":[{"address":"0.0.0.0","port":1}]}}]}`
	)
	for _, line := range []string{
		"trojan://fixture@edge.example.org:443#Live",
		"ss://dGVzdDp0ZXN0@edge.example.org:443#Live",
		"hysteria2://fixture@[2001:db8::1]:443/#Live",
	} {
		for _, raw := range []string{line, base64.StdEncoding.EncodeToString([]byte(line))} {
			if got := clientContent([]byte(raw), "ACTIVE", nil); got != "endpoints" {
				t.Errorf("active URI classified as %s", got)
			}
		}
		if got := clientContent([]byte(notice+"\n"+line), "EXPIRED", []string{"Expired"}); got != "endpoints" {
			t.Errorf("remaining URI classified as %s", got)
		}
	}
	for _, outbound := range []string{
		`{"protocol":"vless","settings":{"address":"edge.example.org","port":443,"id":"fixture"}}`,
		`{"protocol":"trojan","settings":{"address":"edge.example.org","port":443}}`,
		`{"protocol":"shadowsocks","settings":{"address":"edge.example.org","port":443}}`,
		`{"protocol":"trojan","settings":{"servers":[{"address":"edge.example.org","port":443}]}}`,
		`{"protocol":"shadowsocks","settings":{"servers":[{"address":"edge.example.org","port":443}]}}`,
		`{"protocol":"hysteria","settings":{"address":"edge.example.org","port":443,"version":2}}`,
	} {
		profile := `{"outbounds":[` + outbound + `,{"protocol":"freedom"},{"protocol":"blackhole"}]}`
		if got := clientContent([]byte(profile), "ACTIVE", nil); got != "endpoints" {
			t.Errorf("active JSON classified as %s", got)
		}
		for _, status := range []string{"EXPIRED", "DISABLED", "LIMITED"} {
			raw := "[" + jsonNotice + "," + profile + "]"
			if got := clientContent([]byte(raw), status, []string{"Expired"}); got != "endpoints" {
				t.Errorf("%s: remaining JSON endpoint classified as %s", status, got)
			}
		}
	}
	for _, input := range []string{
		"trojan://fixture@0.0.0.0:1#Expired",
		"unsupported://fixture@edge.example.org:443",
		`{"remarks":"Expired","outbounds":[{"protocol":"trojan","settings":{"servers":[{"address":"0.0.0.0","port":1}]}}]}`,
		`{"outbounds":[{"protocol":"dns","settings":{"address":"resolver.example.org","port":53}}]}`,
		`{"outbounds":[{"protocol":"trojan","settings":{"servers":[]}}]}`,
		`{"outbounds":[{"protocol":"hysteria","settings":{"address":"edge.example.org","port":65536}}]}`,
	} {
		if got := clientContent([]byte(input), "EXPIRED", []string{"Expired"}); got != "unknown" {
			t.Errorf("unrecognized client format classified as %s", got)
		}
	}
}

func TestFlatDeliveryNotices(t *testing.T) {
	notice := []byte(`{"remarks":"Expired","outbounds":[{"protocol":"vless","settings":{"address":"0.0.0.0","port":1}}]}`)
	if got := clientContent(notice, "EXPIRED", []string{"Expired"}); got != "remarks" {
		t.Fatal(got)
	}
	for _, layout := range []string{
		`"address":"edge.example.org","port":443,"vnext":[{"address":"0.0.0.0","port":1}]`,
		`"vnext":[{"address":"0.0.0.0","port":1},{"address":"edge.example.org","port":443}]`,
		`"vnext":null,"address":"edge.example.org","port":443`,
	} {
		raw := []byte(`{"remarks":"Expired","outbounds":[{"protocol":"vless","settings":{` + layout + `}}]}`)
		if clientContent(raw, "ACTIVE", nil) != "unknown" || clientContent(raw, "EXPIRED", []string{"Expired"}) != "endpoints" {
			t.Fatal("ambiguous response hid a live endpoint or certified an active profile")
		}
	}
}

func TestDeliveryMatchesEveryRemarkInOrder(t *testing.T) {
	const prefix = "vless://test@0.0.0.0:1#"
	first, second := prefix+"%20Expired%20", prefix+"Renew%20now"
	expected := []string{" Expired ", "Renew now"}
	for input, want := range map[string]string{
		first + "\n" + second:                 "remarks",
		second + "\n" + first:                 "placeholder",
		first:                                 "placeholder",
		prefix + "Expired\n" + second:         "placeholder",
		first + "\n" + second + "\n" + second: "placeholder",
	} {
		if got := clientContent([]byte(input), "EXPIRED", expected); got != want {
			t.Errorf("multi-line notice classified as %s, want %s", got, want)
		}
	}
}
