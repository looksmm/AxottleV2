package flowtools

import (
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"

	"github.com/looksmm/AxottleV2/internal/xraycfg"
)

// Entry and pool drafts use the same origin semantics. In unmarked documents
// only the former factory pair and a single known node domain are defaults.
func realityEndpoint(data map[string]any, n nodeMeta) (names []string, target string) {
	r, _ := data["reality"].(map[string]any)
	for _, raw := range sliceStrings(r["serverNames"]) {
		if v := strings.TrimSpace(raw); v != "" && !slices.Contains(names, v) {
			names = append(names, v)
		}
	}
	target = strings.TrimSpace(stringVal(r["dest"]))
	domain := strings.TrimSpace(n.Domain)
	prior := strings.TrimSpace(stringVal(data["node_domain"]))
	manual, explicit := data["manual_reality"].(bool)
	generated := func(host string) bool {
		return host != "" && (len(names) == 0 || len(names) == 1 && strings.EqualFold(names[0], host)) && (target == "" || strings.EqualFold(target, host+":443") || strings.EqualFold(target, host+":8443"))
	}
	factory := strings.EqualFold(target, "www.microsoft.com:443") && generated("www.microsoft.com")
	if !manual && (explicit || generated(prior) || factory) {
		port := ":443"
		if strings.HasSuffix(target, ":8443") {
			port = ":8443"
		}
		if domain != "" {
			return []string{domain}, domain + port
		}
		// Never apply a different node's generated name to an unbound member.
		if len(sliceStrings(data["assigned_node_ids"])) > 1 || factory || explicit {
			return nil, ""
		}
	}
	if len(names) == 0 {
		if host := firstNonEmpty(stringVal(data["serverName"]), stringVal(data["sni"]), domain, prior); host != "" {
			names = []string{host}
		}
	}
	if target == "" && len(names) > 0 {
		target = names[0] + ":443"
	}
	return names, target
}

func compileFlow(data map[string]any, network, security string) string {
	if network != "raw" || security != "tls" && security != "reality" || transportName(data, "flow") == "none" {
		return ""
	}
	return "xtls-rprx-vision"
}

func vlessSettings(client map[string]any, network, security string) map[string]any {
	settings := map[string]any{"clients": []map[string]any{client}, "decryption": "none"}
	// Remnawave replaces the sample clients on apply. Keep the profile
	// setting as well, including explicit opt-out from the RAW default.
	if network == "raw" && (security == "reality" || security == "tls") {
		settings["flow"] = stringVal(client["flow"])
	}
	return settings
}

func validateTransit(data map[string]any) error {
	if wantsHysteria(data) || !slices.Contains([]string{"", "reality"}, transportName(data, "security")) ||
		!slices.Contains([]string{"", "tcp", "raw", "grpc", "xhttp", "splithttp"}, transportName(data, "transport")) {
		return errors.New("Для транзита выберите VLESS + REALITY и TCP, XHTTP или gRPC. Hysteria2 доступен для прямого входа.")
	}
	return validateVLESS(data)
}

func configureTransitXHTTP(out, in map[string]any, data map[string]any, defaults flowconfig.XHTTP) error {
	if normalizeCompileNetwork(transportName(data, "transport")) != "xhttp" {
		return nil
	}
	ts, _ := data["transport_settings"].(map[string]any)
	if raw := ts["extra"]; raw != nil {
		opts, err := flowconfig.ParseXHTTPExtra(raw)
		if err != nil {
			return err
		}
		defaults = opts
	}
	if !defaults.Managed {
		return nil
	}
	extra := defaults.Extra(nil)
	// xmux is a client option. The listener only needs the matching padding.
	client := out["streamSettings"].(map[string]any)["xhttpSettings"].(map[string]any)
	server := in["streamSettings"].(map[string]any)["xhttpSettings"].(map[string]any)
	for k, v := range extra {
		client[k] = v
	}
	if v, ok := extra["xPaddingBytes"]; ok {
		server["xPaddingBytes"] = v
	}
	return nil
}

func warpMode(data map[string]any) string {
	mode := transportName(data, "backend")
	if mode == "" {
		mode = "native_wireguard"
	}
	if mode == "native_wireguard" && data["with_psiphon"] == true {
		return "hybrid"
	}
	return mode
}

func validateWarp(block dcBlock) []map[string]any {
	if block.Type != "warp" {
		return nil
	}
	mode := warpMode(block.Data)
	if !slices.Contains([]string{"native_wireguard", "psiphon", "hybrid"}, mode) {
		return []map[string]any{protocolIssue(block.ID, "Выберите WARP, Psiphon или совместный режим.")}
	}
	if port, has := block.Data["psiphon_port"]; has && (!wholeNumber(port) || intVal(port) < 1 || intVal(port) > 65535) {
		return []map[string]any{protocolIssue(block.ID, "Укажите порт Psiphon от 1 до 65535.")}
	}
	return nil
}

// A shared port can only use one service and RAW flow policy. Never switch
// other subscribers to a different transport when adding a second Flow.
func checkSharedTransport(want, live map[string]any) error {
	if !compatibleTCP(want, live) {
		return errors.New("Транспорт не совпадает с действующим входом. Выберите свободный TCP-порт.")
	}
	a, _ := want["streamSettings"].(map[string]any)
	b, _ := live["streamSettings"].(map[string]any)
	if a["network"] == nil || b["network"] == nil {
		return nil
	}
	switch normalizeCompileNetwork(stringVal(a["network"])) {
	case "raw":
		x, _ := want["settings"].(map[string]any)
		y, _ := live["settings"].(map[string]any)
		if inboundVlessFlow("raw", x) != inboundVlessFlow("raw", y) {
			return errors.New("На общем порту отличается настройка Vision. Согласуйте режим или укажите свободный TCP-порт.")
		}
	case "xhttp":
		x, _ := a["xhttpSettings"].(map[string]any)
		y, _ := b["xhttpSettings"].(map[string]any)
		// Native TLS and CDN are checked against their own, stricter
		// authority and path policies. A shared REALITY listener cannot
		// safely serve an unrelated route with a different HTTP identity.
		if a["security"] == "reality" {
			if firstNonEmpty(stringVal(x["path"]), "/") != firstNonEmpty(stringVal(y["path"]), "/") || !strings.EqualFold(stringVal(x["host"]), stringVal(y["host"])) {
				return errors.New("Host или путь XHTTP отличается от общего входа REALITY. Сверьте настройки или выберите свободный порт.")
			}
			client := xraycfg.ClientMode(stringVal(x["mode"]), "reality", false)
			if !xraycfg.AcceptsMode(stringVal(y["mode"]), client) || xraycfg.ClientMode(stringVal(y["mode"]), "reality", false) != client {
				return errors.New("Режим клиента XHTTP не совпадает с выдачей общего входа REALITY. Сверьте режимы или выберите свободный порт.")
			}
		}
	case "grpc":
		x, _ := a["grpcSettings"].(map[string]any)
		y, _ := b["grpcSettings"].(map[string]any)
		if stringVal(x["serviceName"]) != stringVal(y["serviceName"]) || stringVal(x["authority"]) != stringVal(y["authority"]) || (x["multiMode"] == true) != (y["multiMode"] == true) {
			return errors.New("Параметры gRPC отличаются от действующего входа. Согласуйте настройки или укажите свободный TCP-порт.")
		}
	}
	if a["security"] == "tls" && !isXHTTPTLS(want) && a["network"] != "ws" && a["tlsSettings"] != nil && b["tlsSettings"] != nil && !reflect.DeepEqual(a["tlsSettings"], b["tlsSettings"]) {
		return errors.New("Параметры TLS отличаются от действующего входа. Проверьте домен и сертификат или укажите свободный TCP-порт.")
	}
	return nil
}
