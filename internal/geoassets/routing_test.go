package geoassets

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestRoutingRules(t *testing.T) {
	rule := func(name string) object {
		return object{"name": name, "enabled": true, "conditions": []any{}, "operator": "AND", "responseType": "XRAY_JSON"}
	}
	for _, cfg := range []object{nil, {"version": "2", "rules": []any{rule("one")}}, {"version": "1", "rules": []any{nil}}, {"version": "1", "rules": []any{object{"name": "only"}}}} {
		if _, err := parseRules(object{"uuid": "s", "responseRules": cfg}); err == nil {
			t.Fatal("accepted invalid settings")
		}
	}
	r1 := rule("one")
	r1["responseModifications"] = object{"headers": []any{object{"key": "Routing", "value": "a"}, object{"key": "ROUTING", "value": "b"}}}
	inactive := rule("inactive")
	inactive["enabled"] = false
	other := rule("other")
	other["responseType"] = "CLASH"
	other["conditions"] = []any{object{"headerName": "user-agent", "operator": "STARTS_WITH", "value": "other"}}
	config := object{"version": "1", "rules": []any{inactive, other, r1, rule("dup"), rule("dup"), rule("all")}}
	s, err := parseRules(object{"uuid": "uuid", "responseRules": config, "customResponseHeaders": object{"RoUting": "previous"}})
	if err != nil || !s.globalRouting {
		t.Fatal(err)
	}
	choices := s.choices("happ")
	if len(choices) != 4 || choices[0].Selectable || choices[1].Selectable || choices[2].Selectable || !choices[3].Selectable || choices[3].HappOnly {
		t.Fatal(choices)
	}
	before := s.revision()
	for _, name := range []string{"inactive", "other", "one", "dup", "missing"} {
		if _, e := s.change(name, "happ", false, true); e == nil {
			t.Fatal(name)
		}
	}
	if _, e := s.change("all", "happ", false, false); e == nil || s.revision() != before {
		t.Fatal("missing confirmation")
	}
	if _, e := s.change("all", "happ", false, true); e != nil {
		t.Fatal(e)
	}
	if s.insertion() != 2 {
		t.Fatal("incorrect precedence")
	}
	r, err := s.change("", "happ", true, false)
	if err != nil || !happOnly(r) || s.find(happRuleName) != 2 || !s.choices("happ")[0].Matches {
		t.Fatal(err)
	}
	if _, e := s.change("", "happ", true, false); e == nil {
		t.Fatal("created twice")
	}
}

type probeTransport func(*http.Request) (*http.Response, error)

func (f probeTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestRoutingProbe(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer mock" {
			t.Error("wrong api request")
		}
		switch r.URL.Path {
		case "/api/users/by-username/test":
			fmt.Fprint(w, `{"response":{"subscriptionUrl":"https://subscription.example/sub/private"}}`)
		case "/api/users/by-username/plain":
			fmt.Fprint(w, `{"response":{"subscriptionUrl":"http://subscription.example/sub/private"}}`)
		case "/api/users/by-username/redirect":
			http.Redirect(w, r, "/api/elsewhere", 302)
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	p := remotePanel{base: server.URL + "/api/", token: "mock"}
	for _, host := range []string{"127.0.0.1:443", "[::1]:443", "10.0.0.1:443", "169.254.169.254:443", "example.org:8080"} {
		if _, err := DialSubscription(context.Background(), "tcp", host); err == nil {
			t.Fatal(host)
		}
	}
	for _, name := range []string{"plain", "redirect", "..", "name?x", "a/b"} {
		if _, err := p.probe(t.Context(), name, "ios", "wanted", nil); err == nil {
			t.Fatal(name)
		}
	}
	for _, tc := range []struct {
		status int
		values []string
		match  bool
	}{
		{200, []string{"wanted"}, true}, {200, nil, false}, {200, []string{"wrong"}, false}, {200, []string{"wanted", "wanted"}, false}, {403, []string{"wanted"}, false}, {302, nil, false},
	} {
		c := &http.Client{CheckRedirect: subscriptionHTTP.CheckRedirect, Transport: probeTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != "https://subscription.example/sub/private" || r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Hwid") != "" || r.Header.Get("X-Device-OS") != "ios" || !strings.HasPrefix(r.UserAgent(), "Happ/") {
				t.Fatal("invalid subscriber request")
			}
			return &http.Response{StatusCode: tc.status, Header: http.Header{"Routing": tc.values, "Location": []string{"https://other.example/"}}, Body: http.NoBody}, nil
		})}
		res, err := p.probe(t.Context(), "test", "ios", "wanted", c)
		if err != nil || res.Matched != tc.match || res.HTTP != tc.status {
			t.Fatalf("%v %v", res, err)
		}
		raw, _ := json.Marshal(res)
		for _, token := range []string{"private", "wanted", "wrong", "mock"} {
			if strings.Contains(string(raw), token) {
				t.Fatal("leaked private data")
			}
		}
	}
}

func TestClientsProbe(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mock" || r.URL.Path != "/api/users/by-username/test" {
			t.Error("wrong api lookup")
		}
		fmt.Fprint(w, `{"response":{"subscriptionUrl":"https://subscription.example/sub/private"}}`)
	}))
	defer server.Close()
	b := &publication{Key: strings.Repeat("a", 32), Options: clientOptions{Origin: "https://demo.com"}}
	p := remotePanel{base: server.URL, token: "mock"}
	for _, f := range formats {
		c := &http.Client{Transport: probeTransport(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") != "" || r.Header.Get("X-Hwid") != "" {
				t.Fatal("exposed credentials")
			}
			if !regexp.MustCompile("(?i)" + f.Pattern).MatchString(r.UserAgent()) {
				t.Fatal("probe does not match its own response rule", f.Key)
			}
			h := http.Header{}
			body := "mock-private-content "
			switch f.Key {
			case "happ":
				h.Set("routing", b.happ())
			case "incy":
				h.Set("autorouting", "incy://autorouting/onadd/"+b.link()+"profile.json")
			case "xray":
				body += "AXO-GEO-DOMAINS"
			case "clash":
				body += providerTag + " " + b.link() + "classic.yaml"
			case "mihomo", "stash":
				body += providerTag + " " + b.link() + "rules.yaml"
			case "singbox":
				body += providerTag + " " + b.link() + "rules.json"
			}
			return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		result, err := p.probeClient(t.Context(), "test", "android", f.Key, b, c)
		if err != nil || !result.Matched || strings.Contains(result.Detail, "private") {
			t.Fatal(f.Key, result, err)
		}
	}
}
