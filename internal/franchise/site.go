package franchise

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2/internal/subpage/horizon"
)

//go:embed checkout.html
var shopHTML string
var shopTemplate = template.Must(template.New("payment").Parse(strings.Replace(shopHTML, "@@ASSETS@@", horizon.FranchiseTags, 1)))

// Public presentation data only. Do not send live Config, Telegram IDs,
// credentials or a subscriber's URL between the two services.
type site struct {
	ArtVariation                                       int
	Favicon                                            string
	Name, Logo, Support, Theme, Accent, Bot, PageTitle string
	Cabinet, OffersRenewal, Promos                     bool
	Plans                                              []offer
	Methods                                            []method
}
type offer struct {
	ID, Name, Price, Description string
	Days, Devices, GB, ExtraGB   int
	Extra                        bool
}
type method struct{ ID, Name string }
type shopView struct {
	site
	Code, Plan, Provider, Promo, Method string
	Price, Payment, Error, State        string
	Selected                            *offer
	Amount                              int64
}

func rub(n int64) string {
	if n < 0 {
		return "-" + rub(-n)
	}
	return fmt.Sprintf("%d,%02d ₽", n/100, n%100)
}
func (s Service) site(ctx context.Context, host, squad string, themeOnly bool) (site, error) {
	var raw []byte
	var v site
	var id string
	var running bool
	if s.DB.QueryRowContext(ctx, `SELECT s.id,s.live,s.username,s.running FROM franchise_services s JOIN franchise_claims h ON h.service=s.id AND h.resource='host:'||$1
 JOIN franchise_claims x ON x.service=s.id AND x.resource='external:'||$2
 WHERE ($3::boolean OR s.live->>'Domain'=$1) AND s.live->>'External'=$2 AND s.deletion IS NULL`, host, squad, themeOnly).Scan(&id, &raw, &v.Bot, &running) != nil {
		return v, ErrAccess
	}
	c, e := liveConfig(raw)
	if e != nil {
		return v, e
	}
	v.Cabinet = running && c.cabinet() && host == c.Domain
	v.Name = c.Name
	v.Logo = siteLogo(c)
	v.Favicon = iconHref(c.Favicon, c.Logo)
	v.Support = c.Support
	v.Theme = c.Business.Theme
	v.ArtVariation = c.Business.ArtVariation
	v.Accent = c.Business.Accent
	v.PageTitle = c.Business.PageTitle
	v.Promos = c.Business.Promo != "" || c.Business.partnerPromos()
	if !running || c.Domain != host {
		return v, nil
	}
	for _, p := range c.Plans {
		if p.Kopecks > 0 {
			v.Plans = append(v.Plans, offer{planID(p), p.Name, rub(p.Kopecks), p.Description, p.Days, p.Devices, p.GB, p.ExtraGB, len(p.Extra) > 0})
		}
	}
	if len(v.Plans) == 0 {
		return v, nil
	}
	rows, e := s.DB.QueryContext(ctx, `SELECT m.provider FROM franchise_merchants m JOIN franchise_services s ON s.id=m.service WHERE s.running AND m.service=$1 AND m.enabled ORDER BY m.provider`, id)
	if e != nil {
		return site{}, ErrUnavailable
	}
	defer rows.Close()
	names := map[string]string{"cardlink": "Cardlink", "rollypay": "RollyPay", "cryptobot": "CryptoBot"}
	for rows.Next() {
		var name string
		if rows.Scan(&name) != nil {
			return site{}, ErrUnavailable
		}
		v.Methods = append(v.Methods, method{name, names[name]})
	}
	v.OffersRenewal = len(v.Methods) > 0
	if themeOnly {
		v.Plans = nil
		v.Methods = nil
	}
	return v, rows.Err()
}
func siteHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self' data:; img-src https: data:; frame-ancestors 'none'; form-action 'self'; base-uri 'none'")
	w.Header().Set("Referrer-Policy", "strict-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}
func (s Service) Store(w http.ResponseWriter, r *http.Request) {
	siteHeaders(w)
	if r.URL.Path == edgePath {
		s.edgeList(w, r)
		return
	}
	host, squad := r.Header.Get("X-Subscription-Host"), r.Header.Get("X-Subscription-Squad")
	if !domainRE.MatchString(host) || !uuidRE.MatchString(squad) || s.DB == nil || s.Vault == nil {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/franchise-store/banner/favicon" && r.Method == "GET" {
		s.favicon(w, r, host, squad)
		return
	}
	if key, ok := strings.CutPrefix(r.URL.Path, "/franchise-store/banner/"); ok && len(strings.TrimSuffix(key, ".ico")) == 64 && idRE.MatchString(strings.TrimSuffix(key, ".ico")) && r.Method == "GET" {
		s.banner(w, r, host, squad, key)
		return
	}
	if r.URL.Path == "/franchise-store/account" {
		s.cabinetAPI(w, r, host, squad)
		return
	}
	themeOnly := r.URL.Path == "/franchise-store/theme" && r.Method == "GET"
	v, e := s.site(r.Context(), host, squad, themeOnly)
	if e != nil {
		http.NotFound(w, r)
		return
	}
	if themeOnly {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
		return
	}
	if r.URL.Path != "/franchise-store/shop" || len(v.Plans) == 0 || len(v.Methods) == 0 {
		http.NotFound(w, r)
		return
	}
	p := shopView{site: v}
	switch r.Method {
	case "GET":
		p.State = "entry"
	case "POST":
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if r.ParseForm() != nil {
			http.Error(w, "Проверьте форму", 400)
			return
		}
		p = s.paymentForm(r.Context(), host, squad, v, r.PostForm)
	default:
		w.WriteHeader(405)
		return
	}
	_ = shopTemplate.Execute(w, p)
}
func (s Service) paymentForm(ctx context.Context, host, squad string, v site, f url.Values) shopView {
	p := shopView{site: v, Code: f.Get("code"), Plan: f.Get("plan"), Provider: f.Get("provider"), Promo: strings.TrimSpace(f.Get("promo"))}
	bad := func() shopView { return shopView{site: v, State: "invalid", Error: errSession.Error()} }
	action := f.Get("action")
	if action == "renew" && v.Cabinet {
		return bad()
	}
	if action == "renew" {
		remote, proof, ok := strings.Cut(f.Get("proof"), ".")
		if !ok {
			return bad()
		}
		var err error
		p.Code, err = s.renewCode(ctx, host, squad, remote, proof)
		if err != nil {
			return bad()
		}
	}
	// Only the plan picker needs a separate lookup. On quote and invoice,
	// checkout validates the session and its plan under the service lock.
	picker := func() shopView {
		selected, err := s.linkDetails(ctx, host, squad, p.Code)
		if err != nil {
			return bad()
		}
		if selected != "" {
			for _, o := range v.Plans {
				if o.ID == selected {
					p.Plans = []offer{o}
					return p
				}
			}
			return bad()
		}
		return p
	}
	if action == "open" || action == "renew" {
		return picker()
	}
	if action != "quote" && action != "invoice" {
		return bad()
	}
	for _, o := range p.Plans {
		if o.ID == p.Plan {
			p.Selected = &o
			break
		}
	}
	for _, m := range p.Methods {
		if m.ID == p.Provider {
			p.Method = m.Name
		}
	}
	if p.Selected == nil || p.Method == "" {
		return bad()
	}
	if action == "invoice" {
		var err error
		p.Amount, err = strconv.ParseInt(f.Get("amount"), 10, 64)
		if err != nil {
			return bad()
		}
	}
	result, err := s.checkout(ctx, host, squad, storeInput{p.Code, p.Plan, p.Provider, p.Promo, p.Amount}, action == "invoice")
	if err == errSession {
		return bad()
	}
	if err != nil {
		p.Error = err.Error()
		return picker()
	}
	p.Amount = result.Amount
	p.Price = rub(result.Amount)
	p.Payment = result.URL
	p.State = result.Status
	if p.State != "quote" {
		p.Code = ""
	}
	return p
}

func (g gate) storeRequest(r *http.Request, path, host, squad string) (*http.Response, error) {
	method := "GET"
	var body io.Reader
	if path == "shop" && r.Method == "POST" {
		method = "POST"
		body = io.LimitReader(r.Body, 4097)
	}
	req, e := http.NewRequestWithContext(r.Context(), method, g.store+"/franchise-store/"+path, body)
	if e != nil {
		return nil, e
	}
	req.Header.Set("X-Subscription-Host", host)
	req.Header.Set("X-Subscription-Squad", squad)
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	timeout := 18 * time.Second
	if path == "theme" {
		timeout = 4 * time.Second
	}
	return g.do(req, timeout)
}
func (g gate) shop(w http.ResponseWriter, r *http.Request, host, squad string) {
	if r.Method == "POST" && (r.Header.Get("Origin") != "https://"+host || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded") {
		w.WriteHeader(403)
		return
	}
	siteHeaders(w)
	res, e := g.storeRequest(r, "shop", host, squad)
	if e != nil {
		w.WriteHeader(503)
		return
	}
	defer res.Body.Close()
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(res.Body, 128<<10))
}

type cachedTheme struct {
	v     site
	until time.Time
}
type themeCache struct {
	sync.Mutex
	values map[string]cachedTheme
}

// Only public branding is cached. Membership and invoices are always
// checked live. A reassigned host cannot use the previous squad's entry.
func (g gate) theme(r *http.Request, host, squad string) (site, error) {
	key := host + "|" + squad
	if t := g.themes; t != nil {
		t.Lock()
		cached := t.values[key]
		t.Unlock()
		if time.Now().Before(cached.until) {
			return cached.v, nil
		}
	}
	res, e := g.storeRequest(r, "theme", host, squad)
	if e != nil {
		return site{}, e
	}
	defer res.Body.Close()
	var v site
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 32<<10)).Decode(&v) != nil || v.Name == "" {
		return site{}, errRemote
	}
	if t := g.themes; t != nil {
		t.Lock()
		defer t.Unlock()
		if t.values == nil || len(t.values) >= 512 {
			t.values = map[string]cachedTheme{}
		}
		t.values[key] = cachedTheme{v, time.Now().Add(30 * time.Second)}
	}
	return v, nil
}

// Match Subscription Page's IsBrowser (9045728). An app may include HTML
// in Accept even for a profile import. Explicit client paths always go to
// Subscription Page regardless of the user agent.
func subscriptionBrowser(r *http.Request) bool {
	if strings.Contains(strings.Trim(r.URL.Path, "/"), "/") {
		return false
	}
	ua := r.UserAgent()
	for _, name := range [...]string{"Mozilla", "Chrome", "Safari", "Firefox", "Opera", "Edge", "TelegramBot", "WhatsApp", "facebookexternalhit", "SteamChat"} {
		if strings.Contains(ua, name) {
			return true
		}
	}
	return false
}

func themeUnavailable(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	http.Error(w, "Страница временно недоступна. Обновите страницу через несколько секунд.", http.StatusServiceUnavailable)
}

func (g gate) branded(w http.ResponseWriter, r *http.Request, host, squad string, a account) bool {
	if g.store == "" {
		return false
	}
	browser := subscriptionBrowser(r)
	v, e := g.theme(r, host, squad)
	if e != nil {
		if browser {
			themeUnavailable(w)
		}
		return browser
	}
	if v.Theme == "" {
		return false
	}
	link := "https://" + host + "/" + url.PathEscape(a.ShortUUID)
	if !browser {
		w.Header().Set("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte(v.Name)))
		w.Header().Set("Profile-Web-Page-Url", link)
		if publicSupport(v.Support) {
			w.Header().Set("Support-Url", v.Support)
		}
		return false
	}
	if v.Cabinet && a.ID > 0 && g.serveCabinet(w, r, host, squad, keyProof(host, a)) {
		return true
	}
	siteHeaders(w)
	sub := horizon.Subscriber{Brand: v.Name, Logo: v.Logo, Support: v.Support, Title: v.PageTitle, Accent: v.Accent, Theme: v.Theme, ArtVariation: v.ArtVariation, Bot: v.Bot, Status: strings.ToUpper(a.Status), Expiry: a.ExpireAt.UTC().Format(time.RFC3339), Limit: "без лимита", LimitBytes: a.TrafficLimitBytes, Devices: a.HWIDDeviceLimit}
	sub.Favicon = v.Favicon
	if a.TrafficLimitBytes > 0 {
		sub.Limit = fmt.Sprintf("%.1f ГБ", float64(a.TrafficLimitBytes)/(1<<30))
	}
	if a.UserTraffic != nil {
		sub.UsedBytes = a.UserTraffic.UsedTrafficBytes
		sub.Used = fmt.Sprintf("%.2f ГБ", float64(sub.UsedBytes)/(1<<30))
	}
	// A cached theme cannot grant cabinet access. A 204 above means this
	// subscription must stay read-only, including its navigation.
	if !v.Cabinet && v.OffersRenewal && a.ID > 0 {
		sub.Proof = fmt.Sprintf("%d.%s", a.ID, hash("renew/"+host+"/"+a.ShortUUID))
	}
	io.WriteString(w, horizon.FranchisePage(sub))
	return true
}
