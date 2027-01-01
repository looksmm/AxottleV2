package geoassets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-sdk/nodediag"

	"github.com/looksmm/AxottleV2/internal/flowprobe"
)

type remotePanel struct{ base, token string }

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

var settingsHTTP = &http.Client{Timeout: 9 * time.Second, CheckRedirect: noRedirect}

func (p remotePanel) request(ctx context.Context, path string, patch object) (object, error) {
	method := "GET"
	if patch != nil {
		method = "PATCH"
	}
	return p.send(ctx, method, path, patch)
}
func (p remotePanel) send(ctx context.Context, method, path string, patch object) (object, error) {
	var body io.Reader
	if patch != nil {
		raw, err := json.Marshal(patch)
		if err != nil {
			return nil, errInvalidRules
		}
		body = bytes.NewReader(raw)
	}
	base := strings.TrimSuffix(strings.TrimRight(p.base, "/"), "/api")
	req, err := http.NewRequestWithContext(ctx, method, base+"/api/"+path, body)
	if err != nil || p.token == "" || req.URL.User != nil || req.URL.RawQuery != "" || req.URL.Fragment != "" {
		return nil, errors.New("Проверьте подключение Remnawave.")
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Accept", "application/json")
	if patch != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := settingsHTTP.Do(req)
	if err != nil {
		return nil, errors.New("Remnawave не ответил. Проверьте подключение.")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("Remnawave вернул HTTP %d. Проверьте права API и настройки.", res.StatusCode)
	}
	if method == "PATCH" || method == "DELETE" {
		return nil, nil
	} // Always read back via GET, even on a timeout.
	var wrapper struct {
		Response any `json:"response"`
	}
	dec := json.NewDecoder(io.LimitReader(res.Body, 4<<20))
	dec.UseNumber()
	if dec.Decode(&wrapper) != nil || wrapper.Response == nil {
		return nil, errInvalidRules
	}
	if path == "hosts" {
		if list, ok := wrapper.Response.([]any); ok {
			return object{"hosts": list}, nil
		}
	}
	if out, ok := wrapper.Response.(object); ok {
		return out, nil
	}
	return nil, errInvalidRules
}
func (p remotePanel) read(ctx context.Context) (*ruleset, error) {
	settings, err := p.request(ctx, "subscription-settings", nil)
	if err != nil {
		return nil, err
	}
	return parseRules(settings)
}

// Test the actual public URL returned by Remnawave. Do not pass an API
// credential, device identifier, proxy settings or redirect to this request.
var subscriberName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func DialSubscription(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, errors.New("invalid subscription host")
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return nil, errors.New("unresolved subscription host")
	}
	for _, ip := range addrs {
		if !nodediag.PublicNodeIP(ip) {
			return nil, errors.New("non-public subscription host")
		}
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	for _, ip := range addrs {
		conn, err := dialer.DialContext(ctx, network, netip.AddrPortFrom(ip, 443).String())
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("unreachable subscription host")
}

var subscriptionHTTP = &http.Client{Timeout: 12 * time.Second, CheckRedirect: noRedirect,
	Transport: &http.Transport{DialContext: DialSubscription, DisableKeepAlives: true, MaxResponseHeaderBytes: 128 << 10, TLSHandshakeTimeout: 5 * time.Second}}

type probeResult struct {
	Delivery *flowprobe.Delivery `json:"delivery,omitempty"`
	HTTP     int                 `json:"http"`
	Matched  bool                `json:"matched"`
	Detail   string              `json:"detail"`
}

func (p remotePanel) probe(ctx context.Context, username, os, want string, client *http.Client) (*probeResult, error) {
	if want == "" {
		return p.probeWith(ctx, username, os, "Happ", "", "AXO-GEO-", true, client)
	}
	return p.probeWith(ctx, username, os, "Happ", "routing", want, false, client)
}
func (p remotePanel) probeClient(ctx context.Context, user, os, app string, b *publication, client *http.Client) (*probeResult, error) {
	agent := map[string]string{"happ": "Happ", "incy": "INCY", "mihomo": "mihomo", "clash": "clash", "stash": "Stash", "singbox": "sing-box", "xray": "v2rayNG"}[app]
	if agent == "" {
		return nil, errChanged
	}
	if b.Policy.Inline() && (app == "happ" || app == "incy") {
		app = "xray"
	}
	header, expected := "", ""
	switch app {
	case "happ":
		header, expected = "routing", b.happ()
	case "incy":
		if b.Options.Inline {
			header, expected = "routing", b.incy()
			break
		}
		header, expected = "autorouting", "incy://autorouting/onadd/"+b.link()+"profile.json"
	case "clash":
		expected = b.link() + "classic.yaml"
	case "mihomo", "stash":
		expected = b.link() + "rules.yaml"
	case "singbox":
		expected = b.link() + "rules.json"
	case "xray":
		expected = "AXO-GEO-"
	}
	return p.probeWith(ctx, user, os, agent, header, expected, b.Policy.Inline(), client)
}
func (p remotePanel) probeWith(ctx context.Context, username, os, agent, header, want string, inline bool, client *http.Client) (*probeResult, error) {
	if !subscriberName.MatchString(username) || username == "." || username == ".." {
		return nil, errors.New("Введите логин тестового пользователя Remnawave.")
	}
	switch os {
	case "android", "ios", "windows", "macos":
	default:
		return nil, errors.New("Выберите платформу.")
	}
	user, err := p.request(ctx, "users/by-username/"+url.PathEscape(username), nil)
	if err != nil {
		return nil, err
	}
	if header == "" && want == "AXO-GEO-" && !activeSubscriber(user, time.Now()) {
		// Inactive users can receive a placeholder with no live routes.
		// Do not fetch a subscription (or report a fictitious HTTP code).
		return &probeResult{Detail: "Для проверки выдачи выберите активного тестового пользователя.", Delivery: &flowprobe.Delivery{Issue: "account"}}, nil
	}
	link, _ := user["subscriptionUrl"].(string)
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Port() != "" && u.Port() != "443" || u.Path == "" {
		return nil, errors.New("Для проверки нужна публичная HTTPS-ссылка подписки на стандартном порту.")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, errors.New("Некорректная ссылка подписки.")
	}
	req.Header.Set("User-Agent", agent+"/1.0/"+os)
	req.Header.Set("X-Device-OS", os)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("Не удалось получить публичную подписку по HTTPS с сервера панели.")
	}
	defer resp.Body.Close()
	out := &probeResult{HTTP: resp.StatusCode}
	if header == "" && resp.StatusCode == 200 {
		const limit = 8 << 20
		data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || len(data) > limit {
			out.Detail = "Не удалось полностью прочитать подписку. Проверьте размер ответа."
			return out, nil
		}
		if want == "AXO-GEO-" {
			p.checkIssuedProfiles(ctx, out, user, inline, resp.Header, data)
			return out, nil
		}
		out.Matched = bytes.Contains(data, []byte(want)) && bytes.Contains(data, []byte(providerTag))
		out.Detail = "В ответе нет признаков правил Direct. Проверьте формат подписки, приоритет правил и применение Flow."
		if out.Matched {
			out.Detail = "В ответе найден маркер Direct. Загрузку правил проверьте на устройстве."
		}
		return out, nil
	}
	values := resp.Header.Values(header)
	switch {
	case resp.StatusCode != 200:
		out.Detail = "Подписка недоступна. Проверьте тестового пользователя, домен и ограничения доступа."
	case len(values) == 0:
		out.Detail = "Заголовок " + header + " отсутствует. Проверьте порядок правил, прокси и ограничения HWID."
	case len(values) > 1:
		out.Detail = "Получено несколько заголовков " + header + ". Проверьте другие источники заголовков."
	case values[0] != want:
		out.Detail = "Заголовок отличается от сохранённого в GeoAssets. Проверьте порядок правил и заголовки сквада."
	default:
		out.Matched = true
		out.Detail = "Сервер подписки вернул один " + header + ", он совпадает с сохранённым профилем."
	}
	return out, nil
}
