package franchise

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Exercise the actual gateway and proxy in memory. The upstream models a
// Remnawave response following refresh of the same subscription URL.
func TestSubscriptionGatewayRefresh(t *testing.T) {
	const host, short, squad = "shop.example.org", "sample", "11111111-1111-1111-1111-111111111111"
	previous := remoteClient
	t.Cleanup(func() { remoteClient = previous })
	status, owner := "ACTIVE", squad
	for _, restricted := range []bool{false, true} {
		t.Run(fmt.Sprintf("restricted=%t", restricted), func(t *testing.T) {
			remoteClient = &http.Client{Transport: roundtrip(func(r *http.Request) (*http.Response, error) {
				if r.Method != "GET" || r.URL.Host != "panel.example.org" {
					t.Fatal("unexpected API request")
				}
				account := obj{"shortUuid": short, "username": "observer", "externalSquadUuid": owner, "status": status, "expireAt": "2031-02-01T10:00:00Z"}
				public := restricted && r.URL.Path == "/api/sub/"+short+"/info"
				if public {
					if r.Header.Get("Authorization") != "" {
						t.Fatal("API credentials in public lookup")
					}
					account = obj{"isFound": true, "user": account}
				} else {
					want := "/api/users/by-short-uuid/" + short
					if restricted {
						want = "/api/users/by-username/observer"
					}
					if r.URL.Path != want || r.Header.Get("Authorization") != "Bearer fixture" {
						t.Fatal("wrong API route or permission")
					}
				}
				rec := httptest.NewRecorder()
				json.NewEncoder(rec).Encode(obj{"response": account})
				return rec.Result(), nil
			})}
			origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/sub/"+short || r.Header.Get("Authorization") != "" {
					t.Fatal("incorrect forwarding")
				}
				if r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" {
					w.WriteHeader(304)
					return
				}
				w.Header().Set("ETag", "stale")
				w.Header().Set("Cache-Control", "public, max-age=86400")
				w.Header().Set("Profile-Web-Page-Url", "http://page:3010/sub/sample")
				w.Header().Set("Support-Url", "http://127.0.0.1/contact")
				address := "edge.example.org:443"
				if status != "ACTIVE" {
					address = "0.0.0.0:1"
				}
				switch r.UserAgent() {
				case "Mozilla":
					io.WriteString(w, "<html>"+status+"</html>")
				case "Happ":
					io.WriteString(w, base64.StdEncoding.EncodeToString([]byte("vless://fixture@"+address+"#"+status)))
				default:
					json.NewEncoder(w).Encode(obj{"remarks": status, "outbounds": []obj{{"address": address}}})
				}
			})
			pageURL, _ := url.Parse("https://page.example.org")
			proxy := &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) { p.SetURL(pageURL) }, ModifyResponse: pageResponse,
				Transport: roundtrip(func(r *http.Request) (*http.Response, error) {
					resp := responseFor(r, origin)
					resp.Request = r
					return resp, nil
				})}
			g := gate{domains: map[string]string{host: squad}, prefix: "sub", byUsername: restricted, page: proxy, api: remote{"https://panel.example.org/api", "fixture"}}
			read := func(handler http.Handler, link, agent string, refresh bool) *httptest.ResponseRecorder {
				r := httptest.NewRequest("GET", link, nil)
				r.Header.Set("User-Agent", agent)
				if agent == "Happ" {
					r.Header.Set("Accept", "text/html")
				} else {
					r.Header.Set("Accept", "*/*")
				}
				if refresh {
					r.Header.Set("If-None-Match", "stale")
					r.Header.Set("If-Modified-Since", "Tue, 01 Jan 2030 00:00:00 GMT")
				}
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				return w
			}
			link := "https://" + host + "/" + short
			// A staged destination may answer the challenge, never the
			// existing subscription URL. Activation preserves the URL for
			// browser, Happ and INCY even with a non-empty upstream prefix.
			if restricted {
				registry := &edgeRegistry{at: time.Now(), attempt: time.Now(), table: map[string]edgeGrant{}}
				grant := edgeGrant{External: squad, Proof: strings.Repeat("a", 64), Expires: time.Now().Unix() + 60}
				registry.table[host] = grant
				g.domains, g.edge = nil, registry
				if read(g, link, "Happ", false).Code != 204 || read(g, "https://"+host+challenge, "Mozilla", false).Code != 200 {
					t.Fatal("pending gateway must only answer the challenge")
				}
				grant.Live = true
				registry.table[host] = grant
			}
			for _, state := range []string{"ACTIVE", "EXPIRED", "ACTIVE", "LIMITED", "DISABLED"} {
				status = state
				for _, app := range []string{"Mozilla", "Happ", "INCY"} {
					direct := read(origin, "https://sub.example.org/sub/"+short, app, false)
					via := read(g, link, app, true)
					if via.Code != 200 || via.Body.String() != direct.Body.String() {
						t.Fatalf("%s %s changed or cached response %d", state, app, via.Code)
					}
					h := via.Header()
					if h.Get("Cache-Control") != "private, no-store" || len(h.Values("Cache-Control")) != 1 || h.Get("ETag") != "" || h.Get("Profile-Web-Page-Url") != link || h.Get("Support-Url") != "" {
						t.Fatal("wrong public headers")
					}
					body := via.Body.String()
					if app == "Happ" {
						decoded, _ := base64.StdEncoding.DecodeString(body)
						body = string(decoded)
					}
					if !strings.Contains(body, state) || app != "Mozilla" && strings.Contains(body, "edge.example.org") != (state == "ACTIVE") {
						t.Fatal("wrong refresh content")
					}
				}
				themed := g
				themed.store = "https://store.example.org"
				themed.themes = &themeCache{values: map[string]cachedTheme{host + "|" + squad: {v: site{Name: "Example", Theme: "horizon"}, until: time.Now().Add(time.Hour)}}}
				if w := read(themed, link, "Mozilla", true); w.Code != 200 || !strings.Contains(w.Body.String(), `"Status":"`+state+`"`) {
					t.Fatal("stale branded browser state")
				}
				for _, client := range []string{"Happ", "INCY", ""} {
					via := read(themed, link, client, true)
					direct := read(origin, "https://sub.example.org/sub/"+short, client, false)
					if via.Code != 200 || via.Body.String() != direct.Body.String() || via.Header().Get("Profile-Web-Page-Url") != link {
						t.Fatalf("branded %s import changed for client %q", state, client)
					}
				}
			}
			if code := read(g, "https://other.example.org/"+short, "Happ", false).Code; code != 404 && !(restricted && code == 204) {
				t.Fatal("accepted wrong domain")
			}
			owner = ""
			if read(g, link, "Mozilla", false).Code != 404 {
				t.Fatal("accepted account outside the partner squad")
			}
			owner = squad
		})
	}
}

func TestSubscriptionBrowser(t *testing.T) {
	for _, ua := range []string{"Mozilla/5.0", "TelegramBot", "WhatsApp/2", "Chrome/134", "Safari", "Firefox", "Opera", "Edge", "facebookexternalhit", "SteamChat"} {
		r := httptest.NewRequest("GET", "https://shop.example.org/sample/", nil)
		r.Header.Set("User-Agent", ua)
		if !subscriptionBrowser(r) {
			t.Errorf("missing browser page for %s", ua)
		}
		r.URL.Path += "json"
		if subscriptionBrowser(r) {
			t.Errorf("explicit client path treated as HTML for %s", ua)
		}
	}
}

func TestSubscriptionGatewayRedirects(t *testing.T) {
	for link, want := range map[string]bool{"https://t.me/help": true, "https://support.example.org": true, "https://page.internal/support": false, "https://127.0.0.1": false, "https://localhost": false, "": false} {
		if publicSupport(link) != want {
			t.Fatal("wrong public support decision")
		}
	}
	ctx := context.WithValue(t.Context(), brandContext{}, subscriptionRoute{host: "shop.example.org", short: "sample"})
	for loc, ok := range map[string]bool{"/sample/": true, "https://shop.example.org/sample/": true, "http://page:3010/sample": false, "//page:3010/sample": false, "https://other.example.org/sample": false, "/\\internal": false} {
		res := &http.Response{Request: httptest.NewRequestWithContext(ctx, "GET", "https://shop.example.org/sample", nil), Header: http.Header{"Location": {loc}}}
		if (pageResponse(res) == nil) != ok {
			t.Errorf("unexpected redirect decision for %q", loc)
		}
	}
}

func TestSubscriptionDomainsPostgres(t *testing.T) {
	s := paidJourneyService(t)
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE system_settings (LIKE public.system_settings INCLUDING ALL)")
	pid, id := uid(), uid()
	live := Config{Connection: "panel", Domain: "published.example.org", External: external, PartnerDomain: true}
	draft := Config{Connection: "other", Domain: "draft.example.org", External: primary}
	exec("INSERT INTO projects(id,name) VALUES($1,$1)", pid)
	exec("INSERT INTO franchise_services(id, project_id, revision, draft, live, published) VALUES($1,$2,2,$3,$4,1)", id, pid, Encode(draft), Encode(live))
	exec("INSERT INTO franchise_claims(resource,service) VALUES ($1,$3),($2,$3)", "host:"+live.Domain, "external:"+external, id)
	exec("INSERT INTO franchise_setup(service,connection,page,squad) VALUES($1,'panel',$2,$3)", id, primary, external)
	check := func(project, connection string, want int) {
		t.Helper()
		rows, err := s.DeliveryDomains(ctx, project, connection, "")
		if err != nil || len(rows) != want {
			t.Fatalf("expected %d, got %d, error %v", want, len(rows), err)
		}
		if want > 0 {
			if rows[0] != (DeliveryDomain{ID: id, Domain: live.Domain, Squad: external, Page: primary, Partner: true, Published: "1"}) {
				t.Fatal("wrong publication")
			}
			if public := string(Encode(rows)); public != `[{"id":"`+id+`","domain":"`+live.Domain+`"}]` {
				t.Fatal("private fields in response")
			}
		}
	}
	check(pid, "panel", 1)
	if rows, err := s.DeliveryDomains(ctx, pid, "panel", "missing"); err != nil || len(rows) != 0 {
		t.Fatal("returned another service")
	}
	check("foreign", "panel", 0)
	check(pid, "other", 0)
	exec("DELETE FROM franchise_claims WHERE resource=$1", "external:"+external)
	check(pid, "panel", 0)
	exec("INSERT INTO franchise_claims(resource,service) VALUES($1,$2)", "external:"+external, id)
	exec("DELETE FROM franchise_claims WHERE resource=$1", "host:"+live.Domain)
	check(pid, "panel", 0)
}
