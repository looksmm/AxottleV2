package franchise

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2/internal/geoassets"
)

const challenge = "/.well-known/axottle-franchise"
const edgeHealthPath = "/internal/franchise-edge-health"
const gateHost = "axottle-domain-gate:3011"

func marker(host, squad string) string { return hash("axottle-v1\n" + host + "\n" + squad) }

var domainClient = func() *http.Client {
	return &http.Client{Timeout: 9 * time.Second, CheckRedirect: remoteClient.CheckRedirect, Transport: &http.Transport{DialContext: geoassets.DialSubscription, DisableKeepAlives: true, MaxResponseHeaderBytes: 16384}}
}

func verifyGateway(ctx context.Context, c Config, proof string) error {
	client := domainClient()
	r, e := http.NewRequestWithContext(ctx, "GET", "https://"+c.Domain+challenge, nil)
	if e != nil {
		return errRemote
	}
	want := marker(c.Domain, c.External)
	if proof != "" {
		nonce := uid()
		r.Header.Set("X-Axottle-Nonce", nonce)
		want = sign(proof, []byte(nonce+"/"+want))
	}
	resp, e := client.Do(r)
	if e != nil {
		switch {
		case strings.Contains(e.Error(), "unresolved subscription"):
			return errors.New("DNS пока не возвращает адрес домена.")
		case strings.Contains(e.Error(), "non-public"):
			return errors.New("Домен должен указывать на публичный адрес.")
		case strings.Contains(e.Error(), "certificate"):
			return errors.New("Сертификат HTTPS не прошёл проверку.")
		default:
			return errors.New("Не удалось открыть домен по HTTPS с сервера панели.")
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode == 204 {
		return errors.New("Домен отвечает пустой страницей HTTP 204. Сервер ещё не направляет запросы в службу выдачи.")
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("Служба выдачи вернула HTTP %d при проверке домена.", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 128))
	if err != nil || string(b) != want {
		return errProof
	}
	return nil
}

// Remnawave authorizes subscription imports even when the optional shop is unavailable.
type brandContext struct{}
type subscriptionRoute struct {
	host, short string
	branded     bool
	flat        bool
}

func publicSupport(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !goodURL(raw) || u.Port() != "" && u.Port() != "443" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return domainRE.MatchString(host) && !strings.HasSuffix(host, ".local") && !strings.HasSuffix(host, ".internal") && !strings.HasSuffix(host, ".localhost")
}

// Subscription responses are per user. Do not reuse a validator for an
// earlier ACTIVE/EXPIRED response, or point a client at the internal page.
func pageResponse(res *http.Response) error {
	route, ok := res.Request.Context().Value(brandContext{}).(subscriptionRoute)
	if !ok {
		return nil // static assets
	}
	res.Header.Del("X-Axottle-Xray-Format")
	if route.flat {
		if err := flatPageResponse(res); err != nil {
			return err
		}
	}
	res.Header.Del("Cache-Control") // gate already sends private, no-store
	res.Header.Del("ETag")
	res.Header.Del("Last-Modified")
	res.Header.Del("Content-Location")
	res.Header.Del("Refresh")
	if locations := res.Header.Values("Location"); len(locations) > 0 {
		u, err := url.Parse(locations[0])
		if len(locations) != 1 || err != nil || u.User != nil || strings.Contains(u.Path, "\\") ||
			strings.HasPrefix(u.Path, "//") || (u.IsAbs() || u.Host != "") && (u.Scheme != "https" || !strings.EqualFold(u.Host, route.host)) {
			return errRemote
		}
	}
	if route.branded {
		for _, k := range []string{"Profile-Title", "Profile-Web-Page-Url", "Support-Url"} {
			res.Header.Del(k)
		}
		return nil
	}
	if len(res.Header.Values("Profile-Web-Page-Url")) != 0 {
		res.Header.Set("Profile-Web-Page-Url", "https://"+route.host+"/"+route.short)
	}
	if values := res.Header.Values("Support-Url"); len(values) > 0 {
		if len(values) != 1 || !publicSupport(values[0]) {
			res.Header.Del("Support-Url")
		}
	}
	return nil
}

type gate struct {
	transport  http.RoundTripper
	store      string
	themes     *themeCache
	api        remote
	domains    map[string]string
	page       http.Handler
	edge       *edgeRegistry
	registry   string
	prefix     string
	byUsername bool
}

// Keep the gateway's outbound requests off the process-wide connection pool.
// In particular, do not replay checkout or cabinet POSTs on a broken connection.
func (g gate) do(req *http.Request, timeout time.Duration) (*http.Response, error) {
	client := http.Client{Transport: g.transport, Timeout: timeout, CheckRedirect: remoteClient.CheckRedirect}
	return client.Do(req)
}

func (g gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	host := strings.ToLower(strings.TrimSuffix(r.Host, ":443"))
	if r.URL.Path == askPath || r.URL.Path == edgeHealthPath {
		if r.Method != "GET" || r.Host != gateHost {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == edgeHealthPath {
			peer, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil || !net.ParseIP(peer).IsLoopback() {
				http.NotFound(w, r)
				return
			}
			// A recently loaded empty registry is healthy. Do not fetch a
			// new registry or disclose any routes during a health check.
			fresh := false
			if g.edge != nil {
				g.edge.mu.RLock()
				fresh = g.edge.table != nil && time.Since(g.edge.at) < time.Minute
				g.edge.mu.RUnlock()
			}
			if !fresh {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if _, allowed := g.edge.lookup(r.Context(), strings.ToLower(r.URL.Query().Get("domain"))); !allowed {
			w.WriteHeader(403)
			return
		}
		w.WriteHeader(200)
		return
	}
	squad, ok := g.domains[host]
	var proof string
	if !ok && g.registry != "" {
		table, e := readRoutes(g.registry)
		if e != nil {
			w.WriteHeader(503)
			return
		}
		v, exists := table[host]
		if exists {
			if len(v.Proof) != 64 || !uuidRE.MatchString(v.External) {
				w.WriteHeader(503)
				return
			}
			squad, proof, ok = v.External, v.Proof, true
		}
	}
	if !ok {
		v, known := g.edge.lookup(r.Context(), host)
		if known && (v.Live || r.URL.Path == challenge) {
			squad, proof, ok = v.External, v.Proof, true
		} else if g.registry != "" || g.edge != nil {
			w.WriteHeader(204)
			return
		}
	}
	if ok && g.store != "" && r.Method == "GET" && r.URL.Path == "/" {
		view, err := g.theme(r, host, squad)
		if err != nil {
			themeUnavailable(w)
			return
		}
		if view.Cabinet {
			r.Header.Del("X-Key-Proof")
			g.serveCabinet(w, r, host, squad, "")
			return
		}
	}
	if ok && g.store != "" && (r.URL.Path == accountPath || r.URL.Path == "/" && r.Method == "POST") && r.URL.RawPath == "" {
		r.Header.Del("X-Key-Proof")
		g.serveCabinet(w, r, host, squad, "")
		return
	}
	// Never send the owner's session to the subscription page service.
	if _, e := r.Cookie(cabinetCookie); e == nil {
		r = r.Clone(r.Context())
		cookies := r.Cookies()
		r.Header.Del("Cookie")
		for _, c := range cookies {
			if c.Name != cabinetCookie {
				r.AddCookie(c)
			}
		}
	}
	if key := assetKey(r.URL.Path); ok && g.store != "" && key != "" && (r.Method == "GET" || r.Method == "HEAD") {
		g.banner(w, r, host, squad, key)
		return
	}
	if ok && g.store != "" && (r.Method == "GET" || r.Method == "HEAD") && r.URL.Path == "/favicon.ico" {
		g.banner(w, r, host, squad, "favicon")
		return
	}
	if ok && g.store != "" && franchiseAsset(w, r) {
		return
	}
	if ok && g.store != "" && r.URL.Path == "/shop" && r.URL.RawPath == "" && (r.Method == "GET" || r.Method == "POST") {
		g.shop(w, r, host, squad)
		return
	}
	if !ok || r.Method != "GET" && r.Method != "HEAD" || r.URL.RawPath != "" || strings.ContainsAny(r.URL.Path, `\%`) || strings.Contains(r.URL.Path, "..") || strings.Contains(r.URL.Path, "//") {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == challenge {
		w.Header().Set("Content-Type", "text/plain")
		result := marker(host, squad)
		if nonce := r.Header.Get("X-Axottle-Nonce"); nonce != "" && proof != "" {
			if len(nonce) != 32 || !idRE.MatchString(nonce) {
				w.WriteHeader(400)
				return
			}
			result = sign(proof, []byte(nonce+"/"+result))
		}
		io.WriteString(w, result)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/assets/") || r.URL.Path == "/favicon.ico" {
		g.page.ServeHTTP(w, r)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) > 2 || !idRE.MatchString(parts[0]) || len(parts) > 1 && parts[1] != "" && !idRE.MatchString(parts[1]) {
		http.NotFound(w, r)
		return
	}
	v, e := g.identity(r.Context(), parts[0])
	if e != nil && !errors.Is(e, errMissing) {
		// An unsuccessful lookup does not mean that the subscriber was removed.
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if e != nil || v.ShortUUID != parts[0] || v.ExternalSquadUUID != squad {
		http.NotFound(w, r)
		return
	}
	if g.branded(w, r, host, squad, v) {
		return
	}
	route := subscriptionRoute{host: host, short: parts[0], branded: w.Header().Get("Profile-Title") != ""}
	route.flat = r.Method == http.MethodGet && r.URL.RawQuery == "axottle_xray=flat" &&
		!subscriptionBrowser(r) && v.Status == "ACTIVE" && v.ExpireAt.After(time.Now()) &&
		!strings.Contains(strings.ToLower(strings.Join(r.Header.Values("Cache-Control"), ",")), "no-transform")
	r = r.Clone(context.WithValue(r.Context(), brandContext{}, route))
	if route.flat {
		// Leave app selection, hardware limits and all authorization to
		// Subscription Page. Only the response representation is requested.
		r.URL.RawQuery = ""
		r.Header.Set("Accept-Encoding", "identity")
	}
	r.Header.Del("If-None-Match")
	r.Header.Del("If-Modified-Since")
	if g.prefix != "" {
		r.URL.Path = "/" + g.prefix + r.URL.Path
	}
	g.page.ServeHTTP(w, r)
}

// Subscription Page tokens may read users by username, but cannot call
// users/by-short-uuid. Check both the current short ID and squad on the
// authoritative account before forwarding a browser or client request.
func (g gate) identity(ctx context.Context, short string) (account, error) {
	var v account
	var username string
	path := "/users/by-short-uuid/" + short
	if g.byUsername {
		var info struct {
			IsFound *bool
			User    struct{ Username, ShortUUID string }
		}
		if err := g.pageLookup(ctx, "/sub/"+short+"/info", false, &info); err != nil {
			return v, err
		}
		if info.IsFound == nil {
			return v, errRemote
		}
		if !*info.IsFound {
			return v, errMissing
		}
		username = info.User.Username
		if info.User.ShortUUID == "" || !idRE.MatchString(username) {
			return v, errRemote
		}
		if info.User.ShortUUID != short {
			return v, errMissing
		}
		path = "/users/by-username/" + username
	}
	if err := g.pageLookup(ctx, path, true, &v); err != nil {
		return account{}, err
	}
	if v.ShortUUID == "" || g.byUsername && v.Username == "" {
		return account{}, errRemote
	}
	if g.byUsername && v.Username != username {
		return account{}, errMissing
	}
	return v, nil
}

func (g gate) pageLookup(ctx context.Context, path string, auth bool, dst any) error {
	req, e := http.NewRequestWithContext(ctx, "GET", g.api.base+path, nil)
	if e != nil {
		return errRemote
	}
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-For", "127.0.0.1")
	if auth {
		req.Header.Set("Authorization", "Bearer "+g.api.token)
	}
	res, e := g.do(req, 9*time.Second)
	if e != nil {
		return errRemote
	}
	defer res.Body.Close()
	var data struct {
		Response  json.RawMessage
		ErrorCode string
	}
	if res.Header.Get("Content-Range") != "" || !readProviderJSON(res, 4<<20, &data) {
		return errRemote
	}
	if res.StatusCode == http.StatusNotFound && (data.ErrorCode == "A025" || data.ErrorCode == "A063") {
		return errMissing
	}
	if res.StatusCode != http.StatusOK || json.Unmarshal(data.Response, dst) != nil {
		return errRemote
	}
	return nil
}

func RunGate(ctx context.Context) error {
	g, err := LoadGateway(os.Getenv("AXOTTLE_FRANCHISE_GATE"))
	if err != nil {
		return err
	}
	g.edge = startEdge(ctx, g.store)
	return serveGate(ctx, g.listen, g)
}

// Gateway serves the configured subscription routes. Only RunGate starts
// the background registry refresh and opens the HTTP listener.
type Gateway struct {
	gate
	listen string
}

// LoadGateway validates the local inventory and builds the HTTP handler.
func LoadGateway(path string) (*Gateway, error) {
	return LoadGatewayWithTransport(path, edgeTransport())
}

// LoadGatewayWithTransport uses the supplied transport for remote calls,
// so an embedded gateway can run against in-memory services.
func LoadGatewayWithTransport(path string, transport http.RoundTripper) (*Gateway, error) {
	var cfg struct {
		Listen, Backend, Page, TokenFile, Registry, Prefix, StoreOrigin string
		SubscriptionPageToken, Container                                bool
		Domains                                                         map[string]string
	}
	invalid := errors.New("проверьте конфигурацию AXOTTLE_FRANCHISE_GATE")
	raw, e := os.ReadFile(path)
	if transport == nil || e != nil || json.Unmarshal(raw, &cfg) != nil || (len(cfg.Domains) == 0 && cfg.Registry == "") {
		return nil, invalid
	}
	cfg.StoreOrigin = strings.TrimSuffix(cfg.StoreOrigin, "/")
	if cfg.StoreOrigin != "" {
		u, err := url.Parse(cfg.StoreOrigin)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return nil, invalid
		}
	}
	for d, id := range cfg.Domains {
		if !domainRE.MatchString(d) || !uuidRE.MatchString(id) {
			return nil, invalid
		}
	}
	if cfg.Registry != "" {
		if _, e = readRoutes(cfg.Registry); e != nil {
			return nil, invalid
		}
	}
	cfg.Prefix = strings.Trim(cfg.Prefix, "/")
	if cfg.Prefix != "" && !regexp.MustCompile(`^[a-zA-Z0-9._~-]+(/[a-zA-Z0-9._~-]+)*$`).MatchString(cfg.Prefix) {
		return nil, invalid
	}
	host, _, e := net.SplitHostPort(cfg.Listen)
	if e != nil || (!cfg.Container && !net.ParseIP(host).IsLoopback()) {
		return nil, invalid
	}
	parse := func(src string) *url.URL {
		u, e := url.Parse(src)
		if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && !(u.Scheme == "http" && (net.ParseIP(u.Hostname()).IsLoopback() || cfg.Container && labelRE.MatchString(u.Hostname()))) {
			return nil
		}
		return u
	}
	page := parse(cfg.Page)
	if page == nil || parse(cfg.Backend) == nil {
		return nil, invalid
	}
	key, e := readSecret(cfg.TokenFile)
	if e != nil {
		return nil, invalid
	}
	proxy := &httputil.ReverseProxy{ModifyResponse: pageResponse, Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(page)
		p.Out.Host = p.In.Host
		p.Out.Header.Del("X-Axottle-Brand")
		p.SetXForwarded()
		if cfg.Container {
			if ip := net.ParseIP(p.In.Header.Get("X-Real-IP")); ip != nil {
				p.Out.Header.Set("X-Forwarded-For", ip.String())
			}
		}
		p.Out.Header.Set("X-Forwarded-Proto", "https")
		for _, k := range []string{"Authorization", "X-Original-URL", "X-Rewrite-URL", "X-Real-IP"} {
			p.Out.Header.Del(k)
		}
	}, ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, "Subscription service unavailable", 502)
	}}
	if page.Scheme == "https" {
		proxy.Transport = transport
	}
	api := remote{strings.TrimSuffix(strings.TrimRight(cfg.Backend, "/"), "/api") + "/api", key}
	return &Gateway{
		listen: cfg.Listen,
		gate: gate{
			transport: transport, store: cfg.StoreOrigin, themes: &themeCache{}, api: api,
			domains: cfg.Domains, page: proxy, registry: cfg.Registry,
			prefix: cfg.Prefix, byUsername: cfg.SubscriptionPageToken,
		},
	}, nil
}
func serveGate(ctx context.Context, listen string, h http.Handler) error {
	srv := http.Server{Addr: listen, Handler: h, ReadTimeout: 20 * time.Second, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 40 * time.Second, IdleTimeout: 60 * time.Second}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	if e := srv.ListenAndServe(); e != http.ErrServerClosed {
		return e
	}
	return nil
}
