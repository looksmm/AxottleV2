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
