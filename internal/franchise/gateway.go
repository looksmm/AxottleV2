package franchise

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/looksmm/axottle/internal/geoassets"
)

const challenge = "/.well-known/axottle-franchise"

func marker(host, squad string) string { return hash("axottle-v1\n" + host + "\n" + squad) }
func verifyGateway(ctx context.Context, c Config) error {
	client := http.Client{Timeout: 9 * time.Second, CheckRedirect: remoteClient.CheckRedirect, Transport: &http.Transport{DialContext: geoassets.DialSubscription, DisableKeepAlives: true, MaxResponseHeaderBytes: 16384}}
	r, e := http.NewRequestWithContext(ctx, "GET", "https://"+c.Domain+challenge, nil)
	if e != nil {
		return errRemote
	}
	resp, e := client.Do(r)
	if e == nil {
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 128))
		if err == nil && resp.StatusCode == 200 && string(b) == marker(c.Domain, c.External) {
			return nil
		}
	}
	return errors.New("Домен не подтвердил привязку к скваду. Проверьте DNS, HTTPS и настройку franchise-gate.")
}

// The gateway runs on a trusted subscription host. It relies on Remnawave,
// never on Axottle's database, Telegram, or the availability of Core.
type gate struct {
	api     remote
	domains map[string]string
	page    http.Handler
}

func (g gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	host := strings.ToLower(strings.TrimSuffix(r.Host, ":443"))
	squad, ok := g.domains[host]
	if !ok || r.Method != "GET" && r.Method != "HEAD" || r.URL.RawPath != "" || strings.ContainsAny(r.URL.Path, `\%`) || strings.Contains(r.URL.Path, "..") || strings.Contains(r.URL.Path, "//") {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == challenge {
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, marker(host, squad))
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
	var v account
	if g.api.call(r.Context(), "GET", "/users/by-short-uuid/"+parts[0], nil, &v) != nil || v.ShortUUID != parts[0] || v.ExternalSquadUUID != squad {
		http.NotFound(w, r)
		return
	}
	g.page.ServeHTTP(w, r)
}
func RunGate(ctx context.Context) error {
	var cfg struct {
		Listen, Backend, Page, TokenFile string
		Domains                          map[string]string
	}
	invalid := errors.New("проверьте конфигурацию AXOTTLE_FRANCHISE_GATE")
	raw, e := os.ReadFile(os.Getenv("AXOTTLE_FRANCHISE_GATE"))
	if e != nil || json.Unmarshal(raw, &cfg) != nil || len(cfg.Domains) == 0 {
		return invalid
	}
	for d, id := range cfg.Domains {
		if !domainRE.MatchString(d) || !uuidRE.MatchString(id) {
			return invalid
		}
	}
	host, _, e := net.SplitHostPort(cfg.Listen)
	if e != nil || !net.ParseIP(host).IsLoopback() {
		return invalid
	}
	parse := func(src string) *url.URL {
		u, e := url.Parse(src)
		if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
			return nil
		}
		return u
	}
	page := parse(cfg.Page)
	if page == nil || parse(cfg.Backend) == nil {
		return invalid
	}
	stat, e := os.Stat(cfg.TokenFile)
	if e != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0077 != 0 {
		return invalid
	}
	key, e := os.ReadFile(cfg.TokenFile)
	if e != nil || len(strings.TrimSpace(string(key))) == 0 {
		return invalid
	}
	proxy := &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(page)
		p.Out.Host = p.In.Host
		p.SetXForwarded()
		p.Out.Header.Set("X-Forwarded-Proto", "https")
		for _, k := range []string{"Authorization", "X-Original-URL", "X-Rewrite-URL", "X-Real-IP"} {
			p.Out.Header.Del(k)
		}
	}, ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, "Subscription service unavailable", 502)
	}}
	srv := http.Server{Addr: cfg.Listen, Handler: gate{remote{strings.TrimSuffix(strings.TrimRight(cfg.Backend, "/"), "/api") + "/api", strings.TrimSpace(string(key))}, cfg.Domains, proxy}, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 40 * time.Second, IdleTimeout: 60 * time.Second}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	if e := srv.ListenAndServe(); e != http.ErrServerClosed {
		return e
	}
	return nil
}
