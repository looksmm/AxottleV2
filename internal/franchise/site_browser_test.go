package franchise

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Run the actual gateway and the client-side widget bundle with two domains.
// All traffic stays on loopback. No customer data or credentials are needed.
func TestFranchiseGatewayBrowser(t *testing.T) {
	if os.Getenv("AXOTTLE_NATIVE_FRANCHISES") != "1" {
		t.Skip("set AXOTTLE_NATIVE_FRANCHISES=1 and install Playwright")
	}
	users := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		short := strings.TrimPrefix(r.URL.Path, "/users/by-short-uuid/")
		squad := external
		if short == "beta" {
			squad = primary
		}
		json.NewEncoder(w).Encode(obj{"response": account{ID: 101, ShortUUID: short, Status: "ACTIVE", ExternalSquadUUID: squad, HWIDDeviceLimit: 3, ExpireAt: time.Now().Add(time.Hour * 48)}})
	}))
	defer users.Close()
	themes := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Header.Get("X-Subscription-Host")
		brand := site{OffersRenewal: true, Name: "Nordline", Theme: "north", Bot: "nordlinebot", Support: "https://support.example"}
		if host == "two.example" {
			brand.Name = "Orbit"
			brand.Theme = "orbit"
			brand.Bot = "orbitbot"
		}
		if r.URL.Path == "/franchise-store/shop" {
			siteHeaders(w)
			brand.Plans = []offer{{"starter", "Стандарт", "500 ₽", "Для работы и поездок. Доступ на трёх устройствах.", 30, 3, 100, 0, false}}
			if host == "two.example" {
				brand.Plans = append(brand.Plans, offer{"year", "Премиум для всей семьи на год", "4 990 ₽", "Подписка на год с дополнительным ключом.", 365, 5, 0, 10, true})
			}
			brand.Methods = []method{{"cardlink", "Cardlink"}, {"rollypay", "RollyPay"}, {"cryptobot", "CryptoBot"}}
			v := shopView{site: brand, State: "entry"}
			if r.Method == "POST" {
				v.State = ""
				v.Code = strings.Repeat("A", 80)
				if r.FormValue("action") != "renew" && (r.FormValue("code") != v.Code || r.FormValue("action") != "open") {
					t.Error("wrong fragment handoff")
				}
			}
			if err := shopTemplate.Execute(w, v); err != nil {
				t.Error(err)
			}
			return
		}
		json.NewEncoder(w).Encode(brand)
	}))
	defer themes.Close()
	g := gate{api: remote{users.URL, "fixture"}, store: themes.URL, themes: &themeCache{}, domains: map[string]string{"one.example": external, "two.example": primary}, page: http.NotFoundHandler()}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = r.Header.Get("X-Example-Host")
		g.ServeHTTP(w, r)
	}))
	defer server.Close()
	if out, err := exec.CommandContext(t.Context(), "node", "site_browser.cjs", server.URL).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
}

// Compare the actual canvases with the editor renderer. A custom icon colour
// must not select the background, even on the guest view of the cabinet.
func TestFranchiseThemeBrowser(t *testing.T) {
	if os.Getenv("AXOTTLE_NATIVE_FRANCHISES") != "1" {
		t.Skip("set AXOTTLE_NATIVE_FRANCHISES=1 and install Playwright")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if Asset(w, r) {
			return
		}
		theme := r.URL.Query().Get("theme")
		const accent = "#ff0000"
		switch r.URL.Path {
		case "/cabinet":
			cabinetHeaders(w)
			c := Config{Name: "Demo", Business: Business{Theme: theme, Accent: accent, ArtVariation: 6}}
			w.Write([]byte(cabinetPage(owner{order: order{Live: c}, Access: "sample"})))
		case "/":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"Guest":true,"Opened":"main","Orders":[],"Options":{},"Site":{},"Keys":[{"Slot":"main","Status":"ACTIVE","Until":"2035-01-01","Devices":3,"URL":"https://demo.example/sample"}]}`))
		case "/sample":
			v := site{Name: "Demo", Theme: theme, Accent: accent, ArtVariation: 6}
			g := gate{store: "https://store.example", themes: &themeCache{values: map[string]cachedTheme{"demo.example|" + external: {v: v, until: time.Now().Add(time.Hour)}}}}
			g.branded(w, r, "demo.example", external, account{ShortUUID: "sample", Status: "ACTIVE"})
		case "/shop":
			siteHeaders(w)
			if err := shopTemplate.Execute(w, shopView{site: site{Name: "Demo", Theme: theme, Accent: accent, ArtVariation: 6}, State: "entry"}); err != nil {
				t.Error(err)
			}
		case "/preview":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<iframe sandbox="allow-scripts" src="/axottle-assets/franchise-preview.html#theme=orbit&accent=%23ff0000&variation=6"></iframe>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	if out, err := exec.CommandContext(t.Context(), "node", "theme_browser.cjs", server.URL).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
}

func TestCabinetLifecycleBrowser(t *testing.T) {
	if os.Getenv("AXOTTLE_NATIVE_FRANCHISES") != "1" {
		t.Skip("set AXOTTLE_NATIVE_FRANCHISES=1 and install Playwright")
	}
	c := Config{Name: "Fixture", Domain: "cabinet.example", Cabinet: &Cabinet{Enabled: true}, Business: Business{Theme: "orbit"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !Asset(w, r) {
			cabinetHeaders(w)
			w.Write([]byte(cabinetPage(owner{order: order{Live: c}})))
		}
	}))
	defer server.Close()
	if output, err := exec.CommandContext(t.Context(), "node", "cabinet_lifecycle.cjs", server.URL).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, output)
	}
}
