package flowtools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/looksmm/axottle/internal/flowconfig"
	"github.com/looksmm/axottle/internal/tcprelay"
)

func cdnInbound(in map[string]any) bool {
	ss, _ := in["streamSettings"].(map[string]any)
	return in["listen"] == "127.0.0.1" && intVal(in["port"]) == flowconfig.YandexPort && in["protocol"] == "vless" && ss["network"] == "xhttp" && ss["security"] == "none"
}
func (n nodeMeta) acceptsCDN(in map[string]any) bool {
	if !cdnInbound(in) || !n.CDN.Valid(n.ID, n.Domain) || !strings.HasPrefix(stringVal(in["tag"]), "entry-") {
		return false
	}
	ss := cloneMap(in["streamSettings"])
	xs := cloneMap(ss["xhttpSettings"])
	delete(xs, "h2Params")
	return reflect.DeepEqual(xs, cloneMap(n.CDN.Server()))
}

func configureCDN(p *palettePlan, n nodeMeta, b dcBlock, in map[string]any) error {
	data := b.Data
	if !n.CDN.Valid(n.ID, n.Domain) || data["cdn_provider"] != "yandex" || len(sliceStrings(data["assigned_node_ids"])) != 1 ||
		data["protocol"] != "vless" || data["transport"] != "xhttp" || data["security"] != "none" || data["reality"] != nil || data["tls"] != nil ||
		data["transport_settings"] != nil || data["advanced"] != nil || len(p.Fronts[n.ID]) != 0 || p.WebPools != nil {
		return errors.New("Для CDN выберите одну установленную ноду Yandex Cloud в отдельном блоке входа. Транспорт, HTTPS и порт определяются установкой.")
	}
	if p.Yandex == nil {
		p.Yandex = map[string]flowconfig.YandexOrigin{}
	}
	if _, exists := p.Yandex[n.ID]; exists {
		return errors.New("Оставьте один блок для этого источника CDN.")
	}
	p.Yandex[n.ID] = n.CDN
	p.ViaEntry = true
	in["listen"], in["port"] = "127.0.0.1", flowconfig.YandexPort
	in["streamSettings"] = map[string]any{"network": "xhttp", "security": "none", "xhttpSettings": n.CDN.Server()}
	return nil
}

// Resolve the provider name once and dial only the public IPv4 returned for
// that name. Keep the customer's hostname for TLS, SNI and HTTP authority.
func yandexName(name string) bool {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	return strings.HasSuffix(name, ".yccdn.ru") && flowconfig.WebDomain(name)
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
func checkYandex(ctx context.Context, n nodeMeta) error {
	y := n.CDN
	if !y.Valid(n.ID, n.Domain) {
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
	tr := &http.Transport{ForceAttemptHTTP2: true, DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp4", net.JoinHostPort(ip, "443"))
	}}
	defer tr.CloseIdleConnections()
	c := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for range 2 {
		nonce := dcRandomHex16()
		req, e := http.NewRequestWithContext(ctx, "GET", "https://"+y.Address+y.Path+"/health?probe="+nonce, nil)
		if e != nil {
			return e
		}
		resp, e := c.Do(req)
		if e != nil {
			return fmt.Errorf("Не подтверждён HTTPS для %s. Проверьте сертификат CDN и доступность ресурса.", y.Address)
		}
		if !cdnAnswer(resp, y.Path, nonce) {
			return fmt.Errorf("%s не вернул свежий ответ источника %s. Проверьте HTTPS, Host, SNI, передачу параметров и отключение кеширования в CDN.", y.Address, y.Origin)
		}
	}
	return nil
}
func cdnAnswer(resp *http.Response, path, nonce string) bool {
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
func cdnHost(payload map[string]any, p hostUpsertParams) error {
	x := flowconfig.YandexClient(p.Path)
	if x == nil || p.Hysteria || p.WSHost != "" || !flowconfig.WebDomain(p.Address) || p.Address != p.SNI || p.Port != 443 {
		return errors.New("Параметры выдачи CDN не совпадают с проверенным входом.")
	}
	payload["host"], payload["path"], payload["sni"] = p.Address, p.Path, p.SNI
	payload["securityLayer"], payload["alpn"], payload["xhttpExtraParams"] = "TLS", "h2", x
	payload["overrideSniFromAddress"], payload["keepSniBlank"] = false, false
	return nil
}
func sameCDNSettings(a, b map[string]any) bool {
	clean := func(v map[string]any) map[string]any {
		ss := cloneMap(v["streamSettings"])
		x, _ := ss["xhttpSettings"].(map[string]any)
		delete(x, "h2Params")
		return ss
	}
	return reflect.DeepEqual(clean(a), clean(b))
}
