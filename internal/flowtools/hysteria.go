package flowtools

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/looksmm/AxottleV2/internal/xraycfg"
)

func protocolIssue(block, msg string) map[string]any {
	return map[string]any{"code": "flow.entry_transport", "severity": "error", "field": "transport", "block_id": block, "message": msg}
}

func transportName(data map[string]any, key string) string {
	return strings.ToLower(strings.TrimSpace(stringVal(data[key])))
}

func hysteriaName(s string) bool { return s == "hysteria" || s == "hysteria2" || s == "hy2" }

func wantsHysteria(data map[string]any) bool {
	return hysteriaName(transportName(data, "transport")) || hysteriaName(transportName(data, "protocol_template")) || hysteriaName(transportName(data, "protocol"))
}

func validateVLESS(data map[string]any) error {
	template := transportName(data, "protocol_template")
	protocol := transportName(data, "protocol")
	if protocol != "" && protocol != "vless" || template != "" && !strings.HasPrefix(template, "vless_") && template != "vless" {
		return errors.New("Этот шаблон протокола не поддерживается сборщиком Flow. Выберите поддерживаемый вход.")
	}
	switch transportName(data, "transport") {
	case "", "raw", "tcp", "ws", "grpc", "httpupgrade", "xhttp", "splithttp":
	default:
		return errors.New("Неизвестный транспорт. Сборка с заменой на RAW запрещена.")
	}
	network := normalizeCompileNetwork(transportName(data, "transport"))
	security := firstNonEmpty(transportName(data, "security"), "reality")
	if security == "reality" {
		reality, _ := data["reality"].(map[string]any)
		if !withoutProxyHeader(reality) {
			return errors.New("Сборщик Flow не передаёт заголовок PROXY цели REALITY. Проверьте xver перед сохранением.")
		}
	}
	flow, ok := data["flow"].(string)
	if !ok && data["flow"] != nil || (flow != "none" && !xraycfg.ValidFlow(network, security, flow)) {
		return errors.New("Vision поддерживается только для VLESS TCP с REALITY или TLS. Для другого транспорта отключите Vision.")
	}
	if network == "xhttp" {
		ts, ok := data["transport_settings"].(map[string]any)
		mode, typed := ts["mode"].(string)
		if !ok && data["transport_settings"] != nil || !typed && ts["mode"] != nil || !xraycfg.ValidMode(mode) {
			return errors.New("Проверьте режим XHTTP. Доступны auto, packet-up, stream-up и stream-one.")
		}
	}
	return nil
}

var hyDomain = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,62}$`)

// Hysteria authentication is provisioned by Remnawave from squad membership.
// Never copy a VLESS client, path, secret, or browser fingerprint into QUIC.
func hysteriaEntry(tag string, data map[string]any, node nodeMeta) (map[string]any, error) {
	for _, key := range []string{"transport", "protocol_template", "protocol"} {
		if v := transportName(data, key); v != "" && !hysteriaName(v) {
			return nil, errors.New("У Hysteria2 несовместимые настройки протокола и транспорта. Выберите Hysteria2 и TLS.")
		}
	}
	if transportName(data, "security") != "tls" {
		return nil, errors.New("Для Hysteria2 требуется TLS 1.3 и ALPN h3.")
	}
	domain := strings.ToLower(strings.TrimSuffix(node.Domain, "."))
	t, _ := data["tls"].(map[string]any)
	if !hyDomain.MatchString(domain) || len(domain) > 253 || (transportName(t, "serverName") != "" && transportName(t, "serverName") != domain) {
		return nil, errors.New("Для Hysteria2 нужен домен ноды с действующим сертификатом и совпадающим SNI.")
	}
	dir := "/etc/letsencrypt/live/" + domain + "/"
	cert, key := dir+"fullchain.pem", dir+"privkey.pem"
	if f := stringVal(t["certificateFile"]); f != "" && f != cert {
		return nil, errors.New("Укажите fullchain.pem из каталога сертификата домена ноды.")
	}
	if f := stringVal(t["keyFile"]); f != "" && f != key {
		return nil, errors.New("Укажите privkey.pem из каталога сертификата домена ноды.")
	}
	if a := sliceStrings(t["alpn"]); len(a) > 0 && !slices.Contains(a, "h3") {
		return nil, errors.New("Добавьте h3 в ALPN для Hysteria2.")
	}
	if v := stringVal(t["maxVersion"]); v != "" && v != "1.3" {
		return nil, errors.New("Для Hysteria2 включите TLS 1.3.")
	}
	adv, _ := data["advanced"].(map[string]any)
	port := 443
	if raw, ok := adv["port"]; ok {
		port = intVal(raw)
		if !validUDPPort(port) || !wholeNumber(raw) {
			return nil, errors.New("Выберите допустимый UDP-порт Hysteria2.")
		}
	}
	listen := firstNonEmpty(stringVal(adv["listen"]), "0.0.0.0")
	if ip, e := netip.ParseAddr(listen); e != nil || (!ip.IsUnspecified() && listen != node.IP && listen != node.IPv6) {
		return nil, errors.New("Проверьте адрес прослушивания UDP на ноде.")
	}
	params, _ := data["hysteria"].(map[string]any)
	congestion := firstNonEmpty(transportName(params, "congestion"), "bbr")
	if !slices.Contains([]string{"bbr", "reno", "cubic"}, congestion) {
		return nil, errors.New("Выберите поддерживаемый режим управления перегрузкой QUIC.")
	}
	quic := map[string]any{"congestion": congestion}
	for _, k := range []string{"maxIdleTimeout", "keepAlivePeriod", "maxIncomingStreams", "maxStreamReceiveWindow", "initStreamReceiveWindow", "maxConnectionReceiveWindow", "initConnectionReceiveWindow"} {
		if raw, ok := params[k]; ok {
			if !wholeNumber(raw) || intVal(raw) < 0 || intVal(raw) > 1<<31-1 {
				return nil, fmt.Errorf("Проверьте параметр QUIC %s.", k)
			}
			quic[k] = intVal(raw)
		}
	}
	if v, ok := params["disablePathMTUDiscovery"].(bool); ok {
		quic["disablePathMTUDiscovery"] = v
	}
	reject, _ := t["rejectUnknownSni"].(bool)
	tls := map[string]any{"serverName": domain, "alpn": []string{"h3"}, "minVersion": "1.3", "maxVersion": "1.3", "rejectUnknownSni": reject, "certificates": []any{map[string]any{"certificateFile": cert, "keyFile": key}}}
	in := map[string]any{"tag": tag, "sniffing": entrySniffing(data)}
	in["listen"], in["port"], in["protocol"] = listen, port, "hysteria"
	in["settings"] = map[string]any{"version": 2, "clients": []any{}}
	in["streamSettings"] = map[string]any{"network": "hysteria", "security": "tls", "tlsSettings": tls, "hysteriaSettings": map[string]any{"version": 2}, "finalmask": map[string]any{"quicParams": quic}}
	return in, nil
}

func wholeNumber(v any) bool {
	switch n := v.(type) {
	case int:
		return true
	case float64:
		return n == float64(int(n))
	}
	return false
}

func validUDPPort(p int) bool { return p > 0 && p <= 65535 && p != 22 }

func isHysteria(in map[string]any) bool {
	return stringVal(in["protocol"]) == "hysteria"
}

func udpInbound(in map[string]any) bool {
	ss, _ := in["streamSettings"].(map[string]any)
	switch transportName(ss, "network") {
	case "hysteria", "hysteria2", "quic", "kcp", "mkcp", "masque":
		return true
	}
	return isHysteria(in) || stringVal(in["protocol"]) == "wireguard"
}

func singleEntryToInternet(in dcCompileInput, entries int, block string) bool {
	if entries != 1 {
		return false
	}
	internet := map[string]bool{}
	for _, b := range in.Blocks {
		switch b.Type {
		case "gateway_root", "entry_node":
		case "internet":
			internet[b.ID] = true
		default:
			return false
		}
	}
	for _, e := range in.Edges {
		if e.SourceBlockID == block && internet[e.TargetBlockID] {
			return true
		}
	}
	return false
}

// A QUIC listener is private to one Flow. Never share by port or splice
// it into a TCP REALITY chain. An earlier fallback stays stable on retry.
func chooseUDPPort(in, live map[string]any, inspected map[int]portInspectState) (int, error) {
	tag, want := stringVal(in["tag"]), intVal(in["port"])
	held := map[int]bool{}
	own := 0
	for _, item := range sliceAny(live["inbounds"]) {
		old := cloneMap(item)
		p := intVal(old["port"])
		if stringVal(old["tag"]) == tag {
			if !isHysteria(old) || own != 0 || p == 0 {
				return 0, errors.New("Конфликт метки входа Hysteria2 в действующем профиле.")
			}
			own = p
		} else if udpInbound(old) {
			held[p] = true
		}
	}
	candidates := append([]int{want}, alternateEntryPorts[:]...)
	if own > 0 && slices.Contains(candidates, own) && inspected[own].OwnedByXray && !held[own] {
		return own, nil
	}
	if !validUDPPort(want) {
		return 0, errors.New("Недопустимый порт UDP.")
	}
	if _, ok := inspected[want]; !ok {
		return 0, errors.New("Агент не подтвердил состояние UDP-порта. Повторите проверку.")
	}
	for _, p := range candidates {
		if inspected[p].Free && !held[p] {
			return p, nil
		}
	}
	return 0, errors.New("Нет подтверждённых свободных UDP-портов для Hysteria2.")
}

// The dedicated entry has a direct outbound. Keep the existing TCP rules,
// balancers and credentials intact, including their order.
func mergeHysteria(existing, fragment, in map[string]any, tag string, port int, legacyRoute string) (map[string]any, string, error) {
	if stringVal(in["tag"]) != tag || intVal(in["port"]) != port || !validUDPPort(port) {
		return nil, "", errors.New("Неверная привязка входа Hysteria2.")
	}
	merged := cloneMap(existing)
	if merged == nil {
		merged = cloneMap(fragment)
	}
	var inputs []any
	for _, v := range sliceAny(merged["inbounds"]) {
		old := cloneMap(v)
		if stringVal(old["tag"]) == tag {
			if !isHysteria(old) {
				return nil, "", errors.New("Метка Hysteria2 уже используется другим входом.")
			}
			continue
		}
		if udpInbound(old) && intVal(old["port"]) == port {
			return nil, "", fmt.Errorf("UDP/%d уже занят в профиле", port)
		}
		inputs = append(inputs, v)
	}
	merged["inbounds"] = append(inputs, cloneMap(in))
	var direct, block bool
	for _, v := range sliceAny(merged["outbounds"]) {
		o := cloneMap(v)
		switch stringVal(o["tag"]) {
		case "DIRECT":
			direct = true
			if stringVal(o["protocol"]) != "freedom" {
				return nil, "", errors.New("Выход DIRECT не является прямым.")
			}
		case "BLOCK":
			block = true
		}
	}
	if !direct {
		merged["outbounds"] = append(sliceAny(merged["outbounds"]), map[string]any{"tag": "DIRECT", "protocol": "freedom"})
	}
	if !block {
		merged["outbounds"] = append(sliceAny(merged["outbounds"]), map[string]any{"tag": "BLOCK", "protocol": "blackhole"})
	}
	routing, _ := merged["routing"].(map[string]any)
	if routing == nil {
		routing = map[string]any{}
		merged["routing"] = routing
	}
	var rules []any
	for _, item := range sliceAny(routing["rules"]) {
		r := cloneMap(item)
		tags := sliceStrings(r["inboundTag"])
		if len(tags) == 1 && tags[0] == tag {
			continue
		}
		if legacyRoute != "" && stringVal(r["vlessRoute"]) == legacyRoute && stringVal(r["outboundTag"]) == "DIRECT" && len(tags) == 1 && strings.HasPrefix(tags[0], "entry-") {
			continue
		}
		rules = append(rules, item)
	}
	if len(rules) == 0 {
		for _, r := range ru5SafetyBlockRules() {
			rules = append(rules, r)
		}
	}
	fr, _ := fragment["routing"].(map[string]any)
	for _, raw := range sliceAny(fr["rules"]) {
		r := cloneMap(raw)
		if stringVal(r["outboundTag"]) != "DIRECT" {
			return nil, "", errors.New("Вход Hysteria2 требует прямой выход.")
		}
		r["inboundTag"] = []any{tag}
		delete(r, "vlessRoute")
		rules = append(rules, r)
	}
	routing["rules"] = rules
	return merged, tag, nil
}

func compatibleTCP(a, b map[string]any) bool {
	if a == nil || b == nil {
		return true
	}
	for _, key := range []string{"protocol", "security", "network"} {
		x, y := a, b
		if key != "protocol" {
			x, _ = a["streamSettings"].(map[string]any)
			y, _ = b["streamSettings"].(map[string]any)
		}
		l, r := transportName(x, key), transportName(y, key)
		if l == "" || r == "" {
			continue
		}
		if key == "network" {
			l, r = normalizeCompileNetwork(l), normalizeCompileNetwork(r)
		}
		if l != r {
			return false
		}
	}
	return true
}
