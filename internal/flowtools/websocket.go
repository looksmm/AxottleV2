package flowtools

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/looksmm/AxottleV2/internal/flowconfig"
)

func wsStream(in map[string]any) (map[string]any, bool) {
	ss, _ := in["streamSettings"].(map[string]any)
	return ss, transportName(ss, "network") == "ws"
}

func wsSettings(ss map[string]any) flowconfig.WebSocket {
	v, _ := ss["wsSettings"].(map[string]any)
	return flowconfig.WebSocket{Host: stringVal(v["host"]), Path: stringVal(v["path"])}
}

// A block represents one certificate owner. Additional origins get their own
// block so paths and certificate files cannot be inherited from the first node.
func configureWebSocket(in, data map[string]any, nodes []string, n nodeMeta, fronts []frontDoor) error {
	ss, ok := wsStream(in)
	if !ok {
		return nil
	}
	if len(nodes) != 1 || len(fronts) > 1 {
		return errors.New("Для WebSocket выберите одну ноду и один публичный адрес на блок.")
	}
	if transportName(data, "security") != "tls" {
		return errors.New("Выберите TLS для входа WebSocket.")
	}
	d := strings.ToLower(n.Domain)
	if !flowconfig.WebDomain(d) {
		return errors.New("Для WebSocket нужен домен ноды с действующим TLS-сертификатом.")
	}
	adv, _ := data["advanced"].(map[string]any)
	if raw, present := adv["port"]; present && (!wholeNumber(raw) || intVal(raw) < 1 || intVal(raw) > 65535 || intVal(raw) == 22) {
		return errors.New("Проверьте TCP-порт WebSocket.")
	}
	endpoint := d
	if len(fronts) > 0 {
		endpoint = fronts[0].Address
	}
	t, ok := data["tls"].(map[string]any)
	if !ok && data["tls"] != nil {
		return errors.New("Проверьте параметры TLS для WebSocket.")
	}
	if t["certificateFile"] != nil || t["keyFile"] != nil || t["certificates"] != nil || t["allowInsecure"] != nil {
		return errors.New("Для WebSocket используется сертификат домена ноды. Произвольные ключи и настройки проверки не поддерживаются.")
	}
	raw, ok := data["transport_settings"].(map[string]any)
	if !ok && data["transport_settings"] != nil {
		return errors.New("Проверьте параметры транспорта WebSocket.")
	}
	for _, field := range []any{raw["path"], raw["host"], t["serverName"]} {
		if field != nil {
			if _, ok := field.(string); !ok {
				return errors.New("Проверьте строковые поля WebSocket.")
			}
		}
	}
	v, err := (flowconfig.WebSocket{Path: stringVal(raw["path"]), Host: stringVal(raw["host"])}).Resolve(endpoint, stringVal(t["serverName"]))
	if err != nil {
		return err
	}
	ss["tlsSettings"] = nodeHTTPServerTLS(d, "http/1.1")
	ss["wsSettings"] = map[string]any{"path": v.Path, "host": v.Host}
	return nil
}

func nodeHTTPServerTLS(domain, alpn string) map[string]any {
	d := strings.ToLower(domain)
	dir := "/etc/letsencrypt/live/" + d + "/"
	return map[string]any{"serverName": d, "alpn": []string{alpn}, "minVersion": "1.2", "certificates": []any{map[string]any{"certificateFile": dir + "fullchain.pem", "keyFile": dir + "privkey.pem"}}}
}

func checkSharedWS(want, live map[string]any) error {
	a, ws := wsStream(want)
	if !ws {
		return nil
	}
	b, isWS := wsStream(live)
	if !isWS || transportName(b, "security") != "tls" || wsSettings(a) != wsSettings(b) {
		return errors.New("Общий вход WebSocket использует другой Host, путь или защиту. Сверьте свойства или выберите свободный порт.")
	}
	at, _ := a["tlsSettings"].(map[string]any)
	bt, _ := b["tlsSettings"].(map[string]any)
	if !strings.EqualFold(stringVal(at["serverName"]), stringVal(bt["serverName"])) || !sameWebCert(at, bt) {
		return errors.New("У общего входа WebSocket не совпадает имя TLS или сертификат.")
	}
	return nil
}

func sameWebCert(a, b map[string]any) bool {
	want, found := sliceAny(a["certificates"]), sliceAny(b["certificates"])
	if len(want) != 1 || len(found) != 1 {
		return false
	}
	x, _ := want[0].(map[string]any)
	y, _ := found[0].(map[string]any)
	for _, field := range []string{"certificateFile", "keyFile"} {
		if stringVal(x[field]) == "" || stringVal(x[field]) != stringVal(y[field]) {
			return false
		}
	}
	return true
}

// A positive inventory record is required at plan time and again before
// applying. Validation does not change the domain or request a certificate.
func validEntryTLS(in map[string]any, domain string) bool {
	ss, _ := wsStream(in)
	if isXHTTPTLS(in) {
		return validXHTTPTLS(in, domain)
	}
	tls, _ := ss["tlsSettings"].(map[string]any)
	return flowconfig.WebDomain(strings.ToLower(domain)) && strings.EqualFold(stringVal(tls["serverName"]), domain) && tls["allowInsecure"] == nil && sameWebCert(nodeHTTPServerTLS(domain, "h2"), tls)
}

func checkWebCertificate(ctx context.Context, db *sql.DB, n nodeMeta, in map[string]any) error {
	ss, ws := wsStream(in)
	if !ws && !isXHTTPTLS(in) && !(ss["security"] == "tls" && ss["tlsSettings"] != nil) {
		return nil
	}
	if !validEntryTLS(in, n.Domain) {
		return errors.New("Проверьте домен и сертификат входа и пересоберите план.")
	}
	var verified bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM node_domains WHERE node_id=$1 AND lower(domain)=lower($2) AND cert_not_after>now() AND coalesce(cert_last_error,'')='')`, n.ID, n.Domain).Scan(&verified); err != nil {
		return errors.New("Не удалось прочитать состояние TLS-сертификата входа.")
	}
	if !verified {
		return errors.New("Подтвердите действующий сертификат домена ноды в разделе «Домены и TLS».")
	}
	return nil
}

// Cloudflare's HTTP proxy accepts these HTTPS ports. This is a local
// compatibility check, never an assertion of DNS ownership or reachability.
func cloudflareHTTPS(port int) bool {
	switch port {
	case 443, 2053, 2083, 2087, 2096, 8443:
		return true
	}
	return false
}
