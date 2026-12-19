package flowtools

import (
	"context"
	"errors"
	"fmt"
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
	if _, err := flowconfig.ReadCDNCascade(data); err != nil {
		return err
	}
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
	for i := range 2 {
		req, nonce, e := flowconfig.CDNProbe(ctx, y.Address, y.Path, i == 1)
		if e != nil {
			return e
		}
		resp, e := c.Do(req)
		if e != nil {
			return fmt.Errorf("Не подтверждён HTTPS для %s. Проверьте сертификат CDN и доступность ресурса.", y.Address)
		}
		if !flowconfig.ValidCDNAnswer(resp, y.Path, nonce) {
			if i == 1 && (resp.StatusCode == 400 || resp.StatusCode == 431 || resp.StatusCode == 413) {
				return fmt.Errorf("%s отклонил запрос с заголовком 16 КиБ. Проверьте лимиты CDN и Nginx.", y.Address)
			}
			return fmt.Errorf("%s не вернул свежий ответ источника %s. Проверьте HTTPS, Host, SNI, передачу параметров и отключение кеширования в CDN.", y.Address, y.Origin)
		}
	}
	return nil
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

// A compiled leg is bound to the reviewed node inventory. The client always
// connects to the CDN hostname, independently of this server-to-server dial.
type cdnLeg struct {
	Node      string `json:"node"`
	Family    string `json:"family"`
	Address   string `json:"address"`
	Source    string `json:"source,omitempty"`
	EntryIPv4 string `json:"entry_ipv4,omitempty"`
}

func cdnTransitLeg(family string, data map[string]any, entry, exit nodeMeta) (cdnLeg, error) {
	leg := cdnLeg{Node: exit.Name, Family: family}
	if family == "ipv4" {
		if !tcprelay.Public(entry.IP) {
			return leg, fmt.Errorf("У входа %s нет публичного IPv4. Проверьте адрес ноды или выберите IPv6.", entry.Name)
		}
		leg.EntryIPv4 = entry.IP
		if !tcprelay.Public(exit.IP) {
			return leg, fmt.Errorf("У выхода %s нет публичного IPv4. Проверьте адрес ноды или выберите IPv6.", exit.Name)
		}
		leg.Address = exit.IP
		return leg, nil
	}
	dial, err := transitDialIPv6(data, exit)
	if err != nil {
		return leg, err
	}
	if dial == "" && family == "ipv6" {
		dial = cascadeIPv6(exit.IPv6)
		if dial == "" {
			return leg, fmt.Errorf("У выхода %s нет публичного IPv6. Выберите IPv4 или проверьте адрес ноды.", exit.Name)
		}
	}
	if dial == "" {
		leg.Address = firstNonEmpty(exit.Domain, exit.IP)
		return leg, nil
	}
	adv, _ := data["advanced"].(map[string]any)
	leg.Source, err = transitSourceIPv6(entry, stringVal(adv["sendThrough"]))
	if err != nil {
		return leg, fmt.Errorf("%s → %s · нет публичного IPv6 у входа. Выберите IPv4 в свойствах входа или настройте IPv6 на сервере.", entry.Name, exit.Name)
	}
	leg.Address = dial
	return leg, nil
}

func (l cdnLeg) valid(entry, exit nodeMeta, peer, pin string) bool {
	if l.Family == "ipv4" {
		return entry.IP == l.EntryIPv4 && tcprelay.Public(entry.IP) && l.Address == exit.IP && tcprelay.Public(exit.IP) && peer == exit.IP && pin == "" && l.Source == ""
	}
	if l.Family == "pool" && l.Source == "" {
		return l.Address == firstNonEmpty(exit.Domain, exit.IP) && peer == "<auto>" && cascadeIPv6(pin) == ""
	}
	return (l.Family == "pool" || l.Family == "ipv6") && peer == l.Address && exit.hasIPv6(peer) && pin == l.Source && entry.hasIPv6(l.Source)
}
