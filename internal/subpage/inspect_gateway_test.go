package subpage

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2/internal/franchise"
	"github.com/looksmm/AxottleV2/internal/remnapage"
	"github.com/looksmm/AxottleV2/internal/subpage/horizon"
)

// Run both Inspect and the configured franchise handler, including its
// reverse proxy, in memory. Only the Remnawave origin, store and transport
// are fixtures. No DNS, sockets, real inventory or subscriber data.
const (
	testPartner = "shop.example.org"
	testSquad   = "11111111-1111-1111-1111-111111111111"
	testPage    = "22222222-2222-2222-2222-222222222222"
	testProbe   = "lifecycle-user"
	testShort   = "private-short-id"
	testLink    = "https://sub.example.org/sub/" + testShort
	testPublic  = "https://" + testPartner + "/" + testShort
)

type deliveryFixture struct {
	t                                   *testing.T
	gateway                             http.Handler
	template, status                    string
	branded, restricted                 bool
	xray, stale, foreign                bool
	direct, forwarded, lookups, imports int
}

func deliveryTemplate(t *testing.T) string {
	var archive bytes.Buffer
	if err := horizon.Archive(&archive); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(&archive)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	files := tar.NewReader(gz)
	for {
		h, err := files.Next()
		if err != nil {
			t.Fatal("missing deployment template", err)
		}
		if h.Name == "index.html" {
			b, err := io.ReadAll(files)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
	}
}

func (f *deliveryFixture) setup() {
	t := f.t
	dir := t.TempDir()
	token, path := filepath.Join(dir, "test-key"), filepath.Join(dir, "gateway.json")
	cfg := map[string]any{
		"Listen": "127.0.0.1:0", "Backend": "https://api.example.org/api",
		"Page": "https://page.example.org", "Prefix": "sub", "TokenFile": token,
		"Domains": map[string]string{testPartner: testSquad}, "SubscriptionPageToken": f.restricted,
	}
	if f.branded {
		cfg["StoreOrigin"] = "https://store.example.org"
	}
	if err := os.WriteFile(token, []byte("gateway-fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, franchise.Encode(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	previousAPI, previousPublic := http.DefaultTransport, publicCheck.Transport
	t.Cleanup(func() { http.DefaultTransport, publicCheck.Transport = previousAPI, previousPublic })
	http.DefaultTransport = inspectTransport(f.origin)
	publicCheck.Transport = inspectTransport(f.public)
	// Recovery tests change the simulated origin after setup. Resolve the
	// current fixture on each call, including calls from the HTTPS proxy.
	var err error
	f.gateway, err = franchise.LoadGatewayWithTransport(path, inspectTransport(func(r *http.Request) (*http.Response, error) {
		return http.DefaultTransport.RoundTrip(r)
	}))
	if err != nil {
		t.Fatal(err)
	}
}

func (f *deliveryFixture) api(w http.ResponseWriter, r *http.Request) {
	t := f.t
	user := map[string]any{
		"username": testProbe, "shortUuid": testShort, "status": f.status,
		"externalSquadUuid": testSquad, "subscriptionUrl": testLink, "hwidDeviceLimit": 0,
		"id": 56789012, "telegramId": 987654321, "expireAt": "2032-01-02T03:04:05Z",
	}
	auth := r.Header.Get("Authorization")
	var body any
	switch auth {
	case "Bearer core-fixture":
		switch r.URL.Path {
		case "/api/subscription-page-configs":
			body = map[string]any{"configs": []remnapage.Page{{ID: testPage, Name: "private-page-name"}}}
		case "/api/system/metadata":
			body = map[string]any{"version": "3.4.5"}
		case "/api/subscription-settings":
			body = map[string]any{"isShowCustomRemarks": false, "customRemarks": map[string][]string{
				"expiredUsers": {"global-expired"}, "limitedUsers": {"global-limited"}, "disabledUsers": {"global-disabled"},
			}}
		case "/api/external-squads":
			body = map[string]any{"externalSquads": []map[string]any{{
				"uuid": testSquad, "subpageConfigUuid": testPage,
				"subscriptionSettings": map[string]bool{"isShowCustomRemarks": true},
				"customRemarks": map[string][]string{
					"expiredUsers": {"notice-EXPIRED"}, "limitedUsers": {"notice-LIMITED"}, "disabledUsers": {"notice-DISABLED"},
				},
			}}}
		case "/api/users/by-username/" + testProbe:
			body = user
		default:
			t.Fatal("unexpected Core API route")
		}
	case "":
		if !f.restricted || r.URL.Path != "/api/sub/"+testShort+"/info" {
			t.Fatal("unexpected public account lookup")
		}
		body = map[string]any{"isFound": true, "user": user}
	case "Bearer gateway-fixture":
		want := "/api/users/by-short-uuid/" + testShort
		if f.restricted {
			want = "/api/users/by-username/" + testProbe
		}
		if r.URL.Path != want {
			t.Fatal("unexpected gateway account lookup")
		}
		f.lookups++
		if f.foreign {
			user["externalSquadUuid"] = "33333333-3333-3333-3333-333333333333"
		}
		body = user
	default:
		t.Fatal("unexpected credentials")
	}
	if err := json.NewEncoder(w).Encode(map[string]any{"response": body}); err != nil {
		t.Fatal(err)
	}
}

func (f *deliveryFixture) origin(r *http.Request) (*http.Response, error) {
	if r.Method != "GET" || r.URL.Scheme != "https" || r.URL.RawQuery != "" {
		f.t.Fatal("unexpected upstream request")
	}
	w := httptest.NewRecorder()
	switch r.URL.Host {
	case "api.example.org":
		f.api(w, r)
	case "store.example.org":
		if !f.branded || r.URL.Path != "/franchise-store/theme" ||
			r.Header.Get("X-Subscription-Host") != testPartner || r.Header.Get("X-Subscription-Squad") != testSquad ||
			r.Header.Get("Authorization") != "" {
			f.t.Fatal("unexpected store request")
		}
		io.WriteString(w, `{"name":"Private brand","theme":"horizon"}`)
	case "page.example.org":
		if r.Host != testPartner || r.URL.Path != "/sub/"+testShort || r.Header.Get("X-Forwarded-Proto") != "https" {
			f.t.Fatal("wrong gateway origin, prefix or account")
		}
		f.forwarded++
		f.page(w, r, true)
	default:
		f.t.Fatal("unexpected upstream host")
	}
	res := w.Result()
	res.Request = r // pageResponse reads the route from the upstream request.
	return res, nil
}

func (f *deliveryFixture) page(w http.ResponseWriter, r *http.Request, forwarded bool) {
	if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Cache-Control") != "no-cache" {
		f.t.Fatal("credentials or missing revalidation on subscription page")
	}
	status := f.status
	if forwarded && f.stale {
		status = "ACTIVE"
	}
	w.Header().Set("Profile-Web-Page-Url", testLink)
	w.Header().Set("ETag", "origin-state")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	switch r.UserAgent() {
	case "Mozilla/5.0":
		if r.Header.Get("Accept") != "text/html" || forwarded && f.branded {
			f.t.Fatal("wrong browser route")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		panel := fmt.Sprintf(`{"response":{"isFound":true,"user":{"shortUuid":%q,"userStatus":%q,"username":%q}}}`, testShort, status, testProbe)
		io.WriteString(w, strings.Replace(f.template, "<%= panelData %>", base64.StdEncoding.EncodeToString([]byte(panel)), 1))
	case "Happ/1.0/android":
		if r.Header.Get("Accept") != "*/*" {
			f.t.Fatal("wrong client content type")
		}
		host, port, remark := "edge.example.org", 443, "private-label"
		if status != "ACTIVE" {
			host, port, remark = "0.0.0.0", 1, "notice-"+status
		}
		const id = "77777777-7777-4777-8777-777777777777"
		if f.xray {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `[{"remarks":%q,"outbounds":[{"protocol":"vless","settings":{"vnext":[{"address":%q,"port":%d,"users":[{"id":%q}]}]}}]}]`, remark, host, port, id)
			return
		}
		raw := fmt.Sprintf("vless://%s@%s:%d#%s", id, host, port, remark)
		io.WriteString(w, base64.StdEncoding.EncodeToString([]byte(raw)))
	default:
		f.t.Fatal("unexpected subscriber client")
	}
}

func (f *deliveryFixture) public(r *http.Request) (*http.Response, error) {
	if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.Scheme != "https" {
		f.t.Fatal("unexpected credentials on public link")
	}
	w := httptest.NewRecorder()
	switch {
	case r.Method == "GET" && r.URL.String() == testLink:
		f.direct++
		f.page(w, r, false)
	case r.Method == "GET" && r.URL.String() == testPublic:
		f.imports++
		f.gateway.ServeHTTP(w, r)
		if w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("ETag") != "" {
			f.t.Fatal("gateway allowed caching per-user data")
		}
		if w.Code == 200 && (r.UserAgent() == "Happ/1.0/android" || !f.branded) &&
			w.Header().Get("Profile-Web-Page-Url") != testPublic {
			f.t.Fatal("gateway changed the public subscription link")
		}
	case r.Method == "HEAD" && r.URL.String() == "https://"+testPartner+"/":
		f.gateway.ServeHTTP(w, r)
	default:
		f.t.Fatal("subscription address changed")
	}
	res := w.Result()
	res.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{
		{NotAfter: time.Date(2040, 1, 1, 0, 0, 0, 0, time.UTC)},
	}}
	return res, nil
}

// Compare the entire JSON against an allowlist. Extra fields, encoded profiles,
// subscription links, usernames and even custom message text must stay private.
func assertPrivateInspection(t *testing.T, d Inspection, status string, direct, public Responses) {
	t.Helper()
	payload, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"domain": testPartner, "prefix": "", "checked": float64(d.Checked),
		"gateway": true, "certificate": "2040-01-01T00:00:00Z", "probe": "checked", "status": status,
		"settings": map[string]any{
			"version": "3.4.5", "pages": float64(1), "custom": true, "squad": "linked", "override": true,
			"remarks": map[string]any{"EXPIRED": true, "LIMITED": true, "DISABLED": true},
		},
		"direct": map[string]any{"browser": direct.Browser, "client": direct.Client},
		"public": map[string]any{"browser": public.Browser, "client": public.Client},
	}
	if d.Checked <= 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: wrong result or unexpected private fields in inspection", status)
	}
}

func TestInspectionGatewayLifecycle(t *testing.T) {
	template := deliveryTemplate(t)
	for _, mode := range []string{"plain", "branded", "page-token", "branded-page-token"} {
		t.Run(mode, func(t *testing.T) {
			f := &deliveryFixture{t: t, template: template, branded: strings.HasPrefix(mode, "branded"), restricted: strings.HasSuffix(mode, "page-token")}
			f.setup()
			w := httptest.NewRecorder()
			f.gateway.ServeHTTP(w, httptest.NewRequest("GET", "https://"+testPartner+"/.well-known/axottle-franchise", nil))
			marker := fmt.Sprintf("%x", sha256.Sum256([]byte("axottle-v1\n"+testPartner+"\n"+testSquad)))
			verified := w.Code == 200 && w.Body.String() == marker
			if !verified {
				t.Fatal("configured gateway did not confirm the partner domain")
			}
			server := Server{Project: "p", Connection: "c", Domain: "sub.example.org", Prefix: "sub", CheckOnly: true, PartnerProbes: &map[string]string{testPartner: testProbe}}
			client := remnapage.Client{Base: "https://api.example.org", Token: "core-fixture"}
			inspect := func(status string, direct, public Responses) {
				t.Helper()
				f.status = status
				f.lookups, f.direct, f.imports, f.forwarded = 0, 0, 0, 0
				d := server.Inspect(t.Context(), client, testPartner, testSquad, testPage, &verified, true)
				assertPrivateInspection(t, d, status, direct, public)
				if f.direct != 2 || f.imports != 2 || f.lookups != 2 {
					t.Fatalf("%s: incomplete gateway inspection", status)
				}
			}
			active := Responses{Browser: "matched", Client: "endpoints"}
			inactive := Responses{Browser: "matched", Client: "remarks"}
			for _, format := range []string{"uri", "xray"} {
				f.xray = format == "xray"
				for _, status := range []string{"ACTIVE", "EXPIRED", "ACTIVE", "LIMITED", "DISABLED"} {
					want := inactive
					if status == "ACTIVE" {
						want = active
					}
					inspect(status, want, want)
					if f.branded && f.forwarded != 1 || !f.branded && f.forwarded != 2 {
						t.Fatal("incorrect number of page refreshes")
					}
				}
			}

			// A stale partner origin must not be hidden by a correct direct path.
			f.stale = true
			wantBrowser := "mismatch"
			if f.branded {
				wantBrowser = "matched" // the gateway renders the current API account
			}
			inspect("EXPIRED", inactive, Responses{Browser: wantBrowser, Client: "endpoints"})

			// The squad can change between the Core check and gateway lookup.
			f.stale, f.foreign = false, true
			inspect("ACTIVE", active, Responses{Browser: "error", Client: "error"})
			if f.forwarded != 0 {
				t.Fatal("reassigned account reached a former franchise")
			}
		})
	}
}
