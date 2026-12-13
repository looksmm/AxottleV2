package franchise

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type roundtrip func(*http.Request) (*http.Response, error)

func (f roundtrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func responseFor(r *http.Request, h http.Handler) *http.Response {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Result()
}
func setupDomains(t *testing.T, pid, cid string) (*manager, map[string][]record) {
	t.Helper()
	dir := t.TempDir()
	file := func(n, v string) string {
		p := filepath.Join(dir, n)
		if e := os.WriteFile(p, []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
		return p
	}
	z := zone{Project: pid, Connection: cid, Suffix: "example.org", Control: "sub.example.org", KeyFile: file("key", strings.Repeat("x", 40))}
	t.Setenv("AXOTTLE_FRANCHISE_ZONES", file("zones", string(Encode([]zone{z}))))
	records := map[string][]record{}
	m := &manager{Zone: z.Suffix, IP: "192.0.2.1", TokenFile: file("token", "test-dns"), Registry: file("routes", "{}"), key: strings.Repeat("x", 40), Reserved: []string{z.Control, "panel.example.org"}, Existing: []string{"existing.example.org"}}
	m.client = &http.Client{Transport: roundtrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.cloudflare.com" || r.Header.Get("Authorization") != "Bearer test-dns" {
			t.Fatal("DNS credentials")
		}
		return responseFor(r, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case "GET":
				json.NewEncoder(w).Encode(obj{"success": true, "result": append([]record{}, records[r.URL.Query().Get("name")]...)})
			case "POST":
				var item record
				if json.NewDecoder(r.Body).Decode(&item) != nil || len(records[item.Name]) != 0 || item.Proxied || item.Content != m.IP || item.Comment == "" {
					t.Fatal("unexpected DNS write")
				}
				item.ID = uid()
				records[item.Name] = []record{item}
				w.WriteHeader(503) // Lost response: require readback, not duplicate creation.
			case "DELETE":
				for h, items := range records {
					if len(items) == 1 && items[0].ID != "" && strings.HasSuffix(r.URL.Path, "/"+items[0].ID) {
						delete(records, h)
						w.WriteHeader(503) // successful delete, lost response
						return
					}
				}
				t.Error("unexpected DNS removal")
			default:
				t.Fatal("unsafe DNS request")
			}
		})), nil
	})}
	old := domainClient
	t.Cleanup(func() { domainClient = old })
	domainClient = func() *http.Client {
		return &http.Client{Transport: roundtrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == z.Control {
				return responseFor(r, m), nil
			}
			return responseFor(r, gate{registry: m.Registry}), nil
		})}
	}
	return m, records
}
func TestManagedBinding(t *testing.T) {
	m, dns := setupDomains(t, "project", "conn")
	cfg := Config{Connection: "conn", External: external, Domain: "a.example.org"}
	check := func(id string, expect error) {
		t.Helper()
		got := (Service{}).bindDomain(t.Context(), "project", id, cfg)
		if got != expect {
			t.Fatalf("%s: got %v want %v", cfg.Domain, got, expect)
		}
	}
	if len(ManagedZones("other")) != 0 || len(ManagedZones("project")["conn"]) != 1 {
		t.Fatal("zone leak")
	}
	if e := (Service{}).bindDomain(t.Context(), "other", "id", cfg); e == nil {
		t.Fatal("other project")
	}
	check("id", nil)
	check("id", nil)
	check("other", errTaken)
	cfg.External = primary
	check("id", errTaken)
	cfg.External = external
	cfg.Domain = "b.example.org"
	check("id", nil)
	list, e := readRoutes(m.Registry)
	if e != nil || len(list) != 2 || len(dns) != 2 || list["a.example.org"].External != external {
		t.Fatal("lost alias")
	}
	cfg.Domain = "panel.example.org"
	check("id", errTaken)
	cfg.Domain = "used.example.org"
	dns[cfg.Domain] = []record{{Name: cfg.Domain, Content: m.IP, Type: "A"}}
	check("id", errTaken)
	cfg.Domain = "existing.example.org"
	dns[cfg.Domain] = []record{{Name: cfg.Domain, Content: m.IP, Type: "A"}}
	check("id", nil)
	dns[cfg.Domain][0].Content = "192.0.2.2"
	check("id", errTaken)
	if dns[cfg.Domain][0].Content != "192.0.2.2" {
		t.Fatal("replaced existing A")
	}
	for _, delta := range []int64{0, -100, 100} {
		b := Encode(binding{Host: "foreign.example.org", External: external, Issued: time.Now().Unix() + delta, Owner: hash("foreign")})
		r := httptest.NewRequest("POST", "https://sub.example.org"+bindPath, bytes.NewReader(b))
		if delta != 0 {
			r.Header.Set("X-Axottle-Binding", sign(m.key, b))
		}
		if responseFor(r, m).StatusCode != 403 {
			t.Fatal("accepted invalid request")
		}
	}
	if len(dns) != 4 {
		t.Fatal("unexpected records")
	}
}
func TestSubscriptionPagePrefix(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Forwarded-Proto") != "https" {
			t.Error("wrong protocol")
		}
		p := strings.Split(r.URL.Path, "/")
		if len(p) != 4 {
			t.Error("wrong path")
			return
		}
		if p[1] == "sub" && p[3] == "info" {
			if r.Header.Get("Authorization") != "" {
				t.Error("leaked credential")
			}
			json.NewEncoder(w).Encode(obj{"response": obj{"isFound": true, "user": obj{"shortUuid": p[2], "username": "u_" + p[2]}}})
		} else if p[1] == "users" && p[2] == "by-username" {
			if r.Header.Get("Authorization") != "Bearer page" {
				t.Error("missing key")
			}
			squad := external
			short := strings.TrimPrefix(p[3], "u_")
			if short == "foreign" {
				squad = primary
			}
			if short == "old" {
				short = "renewed"
			}
			json.NewEncoder(w).Encode(obj{"response": obj{"username": p[3], "shortUuid": short, "externalSquadUuid": squad}})
		} else {
			http.Error(w, "access denied", 403)
		}
	}))
	defer api.Close()
	g := gate{byUsername: true, api: remote{api.URL, "page"}, prefix: "custom", domains: map[string]string{"a.example": external}, page: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, r.URL.RequestURI()) })}
	for path, want := range map[string]string{"/valid": "/custom/valid", "/valid/xray?x=1": "/custom/valid/xray?x=1", "/assets/.app-config-v2.json": "/assets/.app-config-v2.json", "/foreign": "", "/old": "", "/invalid/../valid": "", "/assets/%2e%2e/valid": ""} {
		r := httptest.NewRequest("GET", "https://a.example"+path, nil)
		res := responseFor(r, g)
		body, _ := io.ReadAll(res.Body)
		if want == "" && res.StatusCode != 404 || want != "" && string(body) != want {
			t.Errorf("%s: %d %q", path, res.StatusCode, body)
		}
	}
}

func TestManagedRelease(t *testing.T) {
	m, dns := setupDomains(t, "project", "conn")
	ctx := t.Context()
	s := Service{}
	const host = "a.example.org"
	const prior = "existing.example.org"
	cfg := Config{Connection: "conn", External: external, Domain: host}
	if e := s.bindDomain(ctx, "project", "owner", cfg); e != nil {
		t.Fatal(e)
	}
	dns[prior] = []record{{Name: prior, Type: "A", Content: m.IP}}
	cfg.Domain = prior
	if e := s.bindDomain(ctx, "project", "owner", cfg); e != nil {
		t.Fatal(e)
	}
	zs, e := zonesFor("project", []string{host})
	if e != nil || len(zs) != 1 {
		t.Fatal(zs, e)
	}
	z := zs[0]
	plans, e := z.cleanup(ctx, "owner", routePlan{})
	if e != nil || len(plans) != 2 || !plans[0].DNS || plans[1].DNS {
		t.Fatal(plans, e)
	}
	if _, e = z.cleanup(ctx, "other", plans[0]); e == nil {
		t.Fatal("cross owner cleanup")
	}
	changed := plans[0]
	changed.Stamp = hash("stale")
	if _, e = z.cleanup(ctx, "owner", changed); e == nil {
		t.Fatal("stale cleanup")
	}
	if len(dns) != 2 {
		t.Fatal("modified before confirmation")
	}
	for _, p := range plans {
		for i := 0; i < 2; i++ {
			if _, e = z.cleanup(ctx, "owner", p); e != nil {
				t.Fatal(e)
			}
		}
	}
	if entries, e := readRoutes(m.Registry); e != nil || len(entries) != 0 || len(dns) != 1 || len(dns[prior]) != 1 {
		t.Fatal("route or DNS ownership")
	}
	cfg.Domain = host
	if e = s.bindDomain(ctx, "project", "owner", cfg); e != nil {
		t.Fatal(e)
	}
	if _, e = z.cleanup(ctx, "owner", plans[0]); e == nil {
		t.Fatal("replayed after rebind")
	}
	dns[host][0].Comment = "manual"
	if _, e = z.cleanup(ctx, "owner", plans[0]); e == nil {
		t.Fatal("stale proof accepted")
	}
	newPlan, e := z.cleanup(ctx, "owner", routePlan{})
	if e != nil || len(newPlan) != 1 || newPlan[0].DNS {
		t.Fatal(newPlan, e)
	}
	if _, e = z.cleanup(ctx, "owner", newPlan[0]); e != nil || len(dns[host]) != 1 {
		t.Fatal("manual DNS modified", e)
	}
}
