package flowtools

import (
	"errors"
	"reflect"
	"strings"

	"github.com/looksmm/axottle/internal/flowconfig"
)

func isXHTTPTLS(in map[string]any) bool {
	ss, _ := in["streamSettings"].(map[string]any)
	return normalizeCompileNetwork(transportName(ss, "network")) == "xhttp" && transportName(ss, "security") == "tls"
}

func configurePublicTLS(in, data map[string]any, n nodeMeta, count, fronts int) error {
	label := transportLabel(in)
	if count != 1 || fronts != 0 {
		return errors.New("Для прямого входа TLS выберите одну ноду на блок без внешнего входа. Для каждой ноды нужен свой сертификат.")
	}
	domain := strings.ToLower(n.Domain)
	if !flowconfig.WebDomain(domain) {
		return errors.New("Для " + label + " укажите домен ноды в разделе «Домены и TLS».")
	}
	adv, ok := data["advanced"].(map[string]any)
	if !ok && data["advanced"] != nil {
		return errors.New("Проверьте параметры входа TLS.")
	}
	if v, ok := adv["port"]; ok && (!wholeNumber(v) || !validTLSPort(intVal(v))) {
		return errors.New("Проверьте TCP-порт " + label + ". Порты SSH и стартового профиля недоступны.")
	}
	if in["listen"] != "0.0.0.0" {
		return errors.New("Для прямого входа XHTTP + TLS требуется публичный адрес прослушивания 0.0.0.0.")
	}
	tls, ok := data["tls"].(map[string]any)
	if !ok && data["tls"] != nil {
		return errors.New("Проверьте параметры TLS.")
	}
	for key := range tls {
		if key != "serverName" && !(key == "minVersion" && isXHTTPTLS(in)) {
			return errors.New("Вход TLS использует проверенный сертификат домена ноды. Уберите дополнительные параметры TLS.")
		}
	}
	ss := in["streamSettings"].(map[string]any)
	if !isXHTTPTLS(in) {
		if tls["serverName"] != nil && !strings.EqualFold(stringVal(tls["serverName"]), domain) {
			return errors.New("Укажите домен ноды как SNI.")
		}
		alpn := "h2"
		if ss["network"] == "httpupgrade" {
			alpn = "http/1.1"
		}
		ss["tlsSettings"] = nodeHTTPServerTLS(domain, alpn)
		return nil
	}
	settings, ok := data["transport_settings"].(map[string]any)
	if !ok && data["transport_settings"] != nil {
		return errors.New("Проверьте параметры XHTTP.")
	}
	for _, v := range []any{tls["serverName"], settings["host"], settings["path"], settings["mode"]} {
		if v == nil {
			continue
		}
		if s, ok := v.(string); !ok || s != strings.TrimSpace(s) {
			return errors.New("Проверьте строковые поля XHTTP и TLS.")
		}
	}
	xs, ok := ss["xhttpSettings"].(map[string]any)
	if !ok {
		return errors.New("Отсутствуют параметры входа XHTTP.")
	}
	if !flowconfig.DirectXHTTP(domain, stringVal(xs["host"]), stringVal(tls["serverName"]), stringVal(xs["path"]), stringVal(xs["mode"])) {
		return errors.New("Проверьте режим XHTTP и путь от / без параметров. Host и SNI должны совпадать с доменом ноды.")
	}
	xs["host"] = domain
	minVersion := flowconfig.DirectXHTTPMinTLS
	if v, provided := tls["minVersion"]; provided {
		if v != "1.2" && v != "1.3" {
			return errors.New("Выберите TLS 1.2–1.3 или только TLS 1.3.")
		}
		minVersion = stringVal(v)
	}
	ss["tlsSettings"] = directXHTTPServerTLS(domain, minVersion)
	return nil
}

func directXHTTPServerTLS(domain, minVersion string) map[string]any {
	tls := nodeHTTPServerTLS(domain, "h2")
	tls["minVersion"] = minVersion
	tls["rejectUnknownSni"] = true
	return tls
}

func validTLSPort(p int) bool { return p > 0 && p <= 65535 && p != 22 && p != 1234 }

// Only reuse a listener with the same authority, protocol and certificate.
// Do not carry arbitrary TLS paths from a graph, an older plan or a different node.
func validXHTTPTLS(in map[string]any, domain string) bool {
	return matchesXHTTPPolicy(in, domain, directXHTTPServerTLS(domain, "1.2")) || matchesXHTTPPolicy(in, domain, directXHTTPServerTLS(domain, "1.3"))
}

func matchesXHTTPPolicy(in map[string]any, domain string, expected map[string]any) bool {
	if !isXHTTPTLS(in) || in["protocol"] != "vless" || !validTLSPort(intVal(in["port"])) {
		return false
	}
	ss, _ := in["streamSettings"].(map[string]any)
	tls, _ := ss["tlsSettings"].(map[string]any)
	xs, _ := ss["xhttpSettings"].(map[string]any)
	// Normalize the compiler's typed slices and the decoded Remnawave JSON
	// before comparing the complete TLS policy, including all key paths.
	return ss["realitySettings"] == nil && reflect.DeepEqual(cloneMap(tls), cloneMap(expected)) &&
		stringVal(xs["host"]) != "" && flowconfig.DirectXHTTP(domain, stringVal(xs["host"]), stringVal(tls["serverName"]), stringVal(xs["path"]), stringVal(xs["mode"]))
}

func checkSharedXHTTPTLS(want, live map[string]any, domain string) error {
	if !isXHTTPTLS(want) && !isXHTTPTLS(live) {
		return nil
	}
	conflict := errors.New("На порту уже работает другой вход. Сверьте настройки TLS, SNI, сертификат, Host, путь и режим XHTTP или выберите свободный TCP-порт.")
	if !validXHTTPTLS(want, domain) || entryPath(want) != entryPath(live) || xhttpMode(want) != xhttpMode(live) {
		return conflict
	}
	if !validXHTTPTLS(live, domain) && !matchesXHTTPPolicy(live, domain, nodeHTTPServerTLS(domain, "h2")) {
		return conflict
	}
	return nil
}

func xhttpMode(in map[string]any) string {
	ss, _ := in["streamSettings"].(map[string]any)
	xs, _ := ss["xhttpSettings"].(map[string]any)
	return stringVal(xs["mode"])
}
