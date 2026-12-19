package flowconfig

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/looksmm/axottle/internal/tcprelay"
)

// CDNProbe checks the HTTP part of the path. The larger probe exercises
// the same header size as one XHTTP upload chunk, without any user data.
func CDNProbe(ctx context.Context, address, path string, large bool) (*http.Request, string, error) {
	if !WebDomain(address) || !cdnPath.MatchString(path) {
		return nil, "", errors.New("Некорректный адрес или путь CDN.")
	}
	nonce := rand.Text()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+address+path+"/health?probe="+nonce, nil)
	if err != nil {
		return nil, "", err
	}
	if large {
		req.Header.Set("X-Axottle-Check", strings.Repeat("x", YandexChunkSize))
	}
	return req, nonce, nil
}

func ValidCDNAnswer(resp *http.Response, path, nonce string) bool {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil || resp.StatusCode != 200 || resp.ProtoMajor != 2 || string(body) != path+":"+nonce {
		return false
	}
	for _, key := range []string{"Cache-Status", "X-Cache", "X-Cache-Status"} {
		if strings.Contains(strings.ToUpper(resp.Header.Get(key)), "HIT") {
			return false
		}
	}
	for _, header := range resp.Header.Values("Cache-Control") {
		for _, directive := range strings.Split(header, ",") {
			if strings.EqualFold(strings.TrimSpace(directive), "no-store") {
				return true
			}
		}
	}
	return false
}

func yandexName(name string) bool {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	return strings.HasSuffix(name, ".yccdn.ru") && WebDomain(name)
}
func yandexTarget(name string, ips []net.IP) string {
	if !yandexName(name) {
		return ""
	}
	for _, ip := range ips {
		if tcprelay.Public(ip.String()) {
			return ip.String()
		}
	}
	return ""
}
func (y YandexOrigin) CheckEdge(ctx context.Context, id, domain string) error {
	if !y.Valid(id, domain) {
		return errors.New("Изменилась привязка домена источника CDN.")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	name, err := net.DefaultResolver.LookupCNAME(ctx, y.Address+".")
	if err != nil || !yandexName(name) {
		return fmt.Errorf("Проверьте CNAME %s на балансировщик Yandex Cloud CDN (*.yccdn.ru).", y.Address)
	}
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", name)
	ip := yandexTarget(name, ips)
	if err != nil || ip == "" {
		return fmt.Errorf("Не получен публичный адрес Yandex Cloud CDN для %s.", y.Address)
	}
	return y.checkHTTPS(ctx, y.Address, ip)
}

// CheckOrigin uses the registered public address. Never follow a redirect
// or resolve an operator-supplied target during a diagnostic request.
func (y YandexOrigin) CheckOrigin(ctx context.Context, id, domain, ip string) error {
	if !y.Valid(id, domain) || !tcprelay.Public(ip) {
		return errors.New("Проверьте адрес источника CDN.")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return y.checkHTTPS(ctx, y.Origin, ip)
}
func (y YandexOrigin) checkHTTPS(ctx context.Context, host, ip string) error {
	tr := &http.Transport{ForceAttemptHTTP2: true, DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp4", net.JoinHostPort(ip, "443"))
	}}
	defer tr.CloseIdleConnections()
	c := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for i := range 2 {
		req, nonce, e := CDNProbe(ctx, host, y.Path, i == 1)
		if e != nil {
			return e
		}
		resp, e := c.Do(req)
		if e != nil {
			return fmt.Errorf("Не подтверждён HTTPS для %s. Проверьте сертификат и доступность ресурса.", host)
		}
		if !ValidCDNAnswer(resp, y.Path, nonce) {
			if host == y.Origin {
				return fmt.Errorf("%s не вернул свежий ответ. Проверьте конфигурацию Nginx и путь источника.", host)
			}
			if i == 1 && (resp.StatusCode == 400 || resp.StatusCode == 431 || resp.StatusCode == 413) {
				return fmt.Errorf("%s отклонил запрос с заголовком 16 КиБ. Проверьте лимиты CDN и Nginx.", host)
			}
			return fmt.Errorf("%s не вернул свежий ответ источника %s. Проверьте HTTPS, Host, SNI, передачу параметров и отключение кеширования в CDN.", host, y.Origin)
		}
	}
	return nil
}
