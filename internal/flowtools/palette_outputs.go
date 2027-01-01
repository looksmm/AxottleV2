package flowtools

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"

	"github.com/looksmm/AxottleV2/internal/xraycfg"
)

type parkInventory struct {
	Proxies map[string]flowconfig.Proxy
	HA      map[string]flowconfig.HAResource
}
type parkReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}
type resourceKeys map[string]string

// Read only the resources in this graph, including HA pool members. Version
// checks at Apply prevent a reassigned listener or changed proxy being used.
func readPark(ctx context.Context, q parkReader, project string, keys resourceKeys) (parkInventory, resourceKeys, error) {
	inv := parkInventory{map[string]flowconfig.Proxy{}, map[string]flowconfig.HAResource{}}
	versions := resourceKeys{}
	todo := make([]string, 0, len(keys))
	for key := range keys {
		todo = append(todo, key)
	}
	for len(todo) > 0 {
		key := todo[0]
		todo = todo[1:]
		if _, done := versions[key]; done {
			continue
		}
		if len(versions) >= 256 {
			return inv, nil, errors.New("слишком много ресурсов Flow")
		}
		kind, id, _ := strings.Cut(key, ":")
		versions[key] = ""
		if !identifier.MatchString(id) {
			continue
		}
		switch kind {
		case "proxy":
			var p flowconfig.Proxy
			e := q.QueryRowContext(ctx, `SELECT id,proxy_type,address,port,coalesce(credential_secret_id,''),extract(epoch from updated_at)::text FROM proxy_park_items WHERE project_id=$1 AND id=$2 AND enabled AND archived_at IS NULL`, project, id).Scan(&p.ID, &p.Type, &p.Address, &p.Port, &p.Secret, &p.Version)
			if errors.Is(e, sql.ErrNoRows) {
				continue
			}
			if e != nil {
				return inv, nil, e
			}
			inv.Proxies[id] = p
			versions[key] = p.Version
		case "ha":
			var h flowconfig.HAResource
			e := q.QueryRowContext(ctx, `SELECT id,name,kind,version,spec_json FROM haproxy_park_resources WHERE project_id=$1 AND id=$2 AND (kind='pool' OR (kind='instance' AND spec_json#>>'{instance,node_id}'=node_id))`, project, id).Scan(&h.ID, &h.Name, &h.Kind, &h.Version, &h.Spec)
			if errors.Is(e, sql.ErrNoRows) {
				continue
			}
			if e != nil {
				return inv, nil, e
			}
			inv.HA[id] = h
			versions[key] = strconv.FormatInt(h.Version, 10)
			var spec flowconfig.HASpec
			if json.Unmarshal(h.Spec, &spec) == nil && spec.Pool != nil {
				for _, m := range spec.Pool.Members {
					todo = append(todo, "ha:"+m.Instance)
				}
			}
		default:
			return inv, nil, errors.New("неверная ссылка на ресурс")
		}
	}
	return inv, versions, nil
}

// A disconnected proxy may stay on the canvas while an operator switches to
// a pool. Only a fully isolated top-level proxy is dormant. A half-connected
// branch, a blocking rule or a pool member still needs normal validation.
func (in dcCompileInput) routedBlocks() ([]dcBlock, []string) {
	if !slices.ContainsFunc(in.Blocks, func(b dcBlock) bool { return b.Type == "external_proxy" }) {
		return in.Blocks, nil
	}
	linked := make(map[string]bool)
	for _, e := range in.Edges {
		linked[e.SourceBlockID], linked[e.TargetBlockID] = true, true
	}
	blocks := make([]dcBlock, 0, len(in.Blocks))
	var detached []string
	for _, b := range in.Blocks {
		if b.Type == "external_proxy" && !linked[b.ID] {
			detached = append(detached, b.ID)
			continue
		}
		blocks = append(blocks, b)
	}
	return blocks, detached
}

// Dropping the last edge must never implicitly route traffic to DIRECT.
// Count only explicit routes that actually produced an outbound rule.
func detachedProxyIssues(ids []string, entries []dcBlock, defaults map[string]int) []map[string]any {
	if len(ids) == 0 {
		return nil
	}
	code, severity := "flow.unused_proxy", "info"
	message := "Внешний прокси без связей останется на схеме. Трафик через него не пойдёт."
	if len(entries) == 0 || slices.ContainsFunc(entries, func(b dcBlock) bool { return defaults[b.ID] != 1 }) {
		code, severity = "flow.invalid_path", "error"
		message = "Внешний прокси отключён. Подключите его или задайте один основной маршрут для каждого входа."
	}
	issues := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		issues = append(issues, map[string]any{
			"code": code, "severity": severity, "block_id": id, "message": message,
			"params": map[string]any{"block_ids": []string{id}},
		})
	}
	return issues
}

func graphResources(in dcCompileInput) resourceKeys {
	keys := resourceKeys{}
	add := func(blocks []dcBlock) {
		for _, b := range blocks {
			if b.Type == "external_proxy" {
				if id := stringVal(b.Data["proxy_park_item_id"]); id != "" {
					keys["proxy:"+id] = ""
				}
			}
			if b.Type == "l4_relay" {
				keys["ha:"+stringVal(b.Data["haproxy_resource_id"])] = ""
			}
		}
	}
	blocks, _ := in.routedBlocks()
	add(blocks)
	for _, p := range in.Pools {
		add(p.Blocks)
	}
	return keys
}

var vlessID = regexp.MustCompile("^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$")
var shortHex = regexp.MustCompile("^([a-fA-F0-9]{2}){0,8}$")

func externalVLESS(raw string) (map[string]any, error) {
	bad := errors.New("Проверьте VLESS-ссылку, UUID, адрес и порт внешней ноды.")
	u, e := url.Parse(strings.TrimSpace(raw))
	if e != nil || u.Scheme != "vless" || u.User == nil || !vlessID.MatchString(u.User.Username()) || u.User.String() != u.User.Username() {
		return nil, bad
	}
	port, e := strconv.Atoi(u.Port())
	if e != nil || !flowconfig.Endpoint(u.Hostname(), port) {
		return nil, bad
	}
	q, e := url.ParseQuery(u.RawQuery)
	if e != nil {
		return nil, bad
	}
	for _, v := range q {
		if len(v) != 1 {
			return nil, bad
		}
	}
	network := firstNonEmpty(q.Get("type"), "tcp")
	switch network {
	case "tcp":
		network = "raw"
	case "splithttp":
		network = "xhttp"
	case "raw", "ws", "grpc", "xhttp":
	default:
		return nil, errors.New("Поддерживаются VLESS TCP, XHTTP, WebSocket и gRPC.")
	}
	flow := q.Get("flow")
	if flow != "" && (flow != "xtls-rprx-vision" || network != "raw") {
		return nil, errors.New("Для Vision выберите TCP.")
	}
	if !slices.Contains([]string{"none", ""}, q.Get("encryption")) || !slices.Contains([]string{"", "none"}, q.Get("headerType")) {
		return nil, bad
	}
	mode := q.Get("mode")
	if network == "xhttp" && !xraycfg.ValidMode(mode) {
		return nil, bad
	}
	stream := buildStreamSettings(network, map[string]any{"path": q.Get("path"), "host": q.Get("host"), "serviceName": q.Get("serviceName"), "authority": q.Get("authority"), "multiMode": mode == "multi", "mode": mode})
	sec := firstNonEmpty(q.Get("security"), "none")
	stream["security"] = sec
	sni := firstNonEmpty(q.Get("sni"), u.Hostname())
	switch sec {
	case "none":
		if flow != "" {
			return nil, bad
		}
	case "tls":
		tls := map[string]any{"serverName": sni}
		if q.Get("fp") != "" {
			tls["fingerprint"] = q.Get("fp")
		}
		if q.Get("alpn") != "" {
			alpn := strings.Split(q.Get("alpn"), ",")
			if !xraycfg.SupportsALPN(network, xraycfg.ClientMode(mode, sec, false), alpn) {
				return nil, errors.New("Указанный ALPN несовместим с транспортом внешней ноды.")
			}
			tls["alpn"] = alpn
		}
		stream["tlsSettings"] = tls
	case "reality":
		key, e := base64.RawURLEncoding.DecodeString(q.Get("pbk"))
		if len(key) != 32 || e != nil || !shortHex.MatchString(q.Get("sid")) || q.Get("sni") == "" {
			return nil, errors.New("Проверьте SNI, публичный ключ и short ID внешней ноды.")
		}
		stream["realitySettings"] = map[string]any{"fingerprint": firstNonEmpty(q.Get("fp"), "chrome"), "serverName": sni, "publicKey": q.Get("pbk"), "shortId": q.Get("sid"), "spiderX": q.Get("spx")}
	default:
		return nil, bad
	}
	return map[string]any{"protocol": "vless", "settings": xraycfg.VLESS(u.Hostname(), port, u.User.Username(), flow), "streamSettings": stream}, nil
}

func isExitBlock(kind string) bool {
	return kind == "external_proxy" || kind == "external_transit_node" || kind == "blackhole"
}
func (a *paletteCompiler) outbound(b dcBlock, path string) (map[string]any, error) {
	var out map[string]any
	tag := "graph-" + dcShortHash(a.flow, path, b.ID) + "-" + dcShortHash(b.ID, a.flow, path)
	switch b.Type {
	case "blackhole":
		response := firstNonEmpty(stringVal(b.Data["response_type"]), "none")
		if response != "none" && response != "http" {
			return nil, errors.New("Для блокировки доступны ответы none и http.")
		}
		out = map[string]any{"protocol": "blackhole", "settings": map[string]any{"response": map[string]any{"type": response}}}
	case "external_transit_node":
		var err error
		out, err = externalVLESS(stringVal(b.Data["vless_uri"]))
		if err != nil {
			return nil, err
		}
	case "external_proxy":
		p := flowconfig.Proxy{Address: stringVal(b.Data["address"]), Port: intVal(b.Data["port"]), Type: stringVal(b.Data["proxy_type"])}
		if id := stringVal(b.Data["proxy_park_item_id"]); id != "" {
			var ok bool
			p, ok = a.park.Proxies[id]
			if !ok {
				return nil, errors.New("Выберите действующий прокси из этого проекта.")
			}
			if p.Secret != "" {
				a.plan.ProxyAuth[tag] = id
			}
		} else if stringVal(b.Data["proxy_uri"])+stringVal(b.Data["auth_user"])+stringVal(b.Data["auth_pass"])+stringVal(b.Data["auth_user_secret_id"])+stringVal(b.Data["auth_pass_secret_id"]) != "" {
			return nil, errors.New("Сохраните прокси с авторизацией в списке прокси проекта и выберите его в блоке.")
		}
		if !flowconfig.Endpoint(p.Address, p.Port) || (p.Type != "http" && p.Type != "socks") {
			return nil, errors.New("Укажите публичный адрес, порт и тип HTTP или SOCKS.")
		}
		out = map[string]any{"protocol": p.Type, "settings": map[string]any{"address": p.Address, "port": p.Port}}
	default:
		return nil, fmt.Errorf("неизвестный тип выхода")
	}
	out["tag"] = tag
	return out, nil
}

// Resolve credentials only for an approved plan, after checking project,
// revision and the destination. Never copy credentials into plan responses.
func (s *LocalReality) authorizeOutputs(ctx context.Context, project string, p *compiledPlanDoc, park parkInventory) error {
	type authorized struct{ outbound, settings map[string]any }
	var pending []authorized
	for i := range p.Profiles {
		for _, item := range sliceAny(p.Profiles[i].Body["outbounds"]) {
			ob, _ := item.(map[string]any)
			id := p.Palette.ProxyAuth[stringVal(ob["tag"])]
			if id == "" {
				continue
			}
			proxy := park.Proxies[id]
			fail := errors.New("Не удалось подтвердить учётные данные прокси. Обновите прокси и пересоберите план.")
			settings, _ := ob["settings"].(map[string]any)
			server, err := xraycfg.Single(proxy.Type, settings)
			if err != nil || len(server) != 2 || s.Secrets == nil || proxy.Secret != "flow-proxy:"+project+":"+id {
				return fail
			}
			if (proxy.Type != "socks" && proxy.Type != "http") || proxy.Type != stringVal(ob["protocol"]) ||
				proxy.Port != xraycfg.Port(server["port"]) || proxy.Address != stringVal(server["address"]) || !flowconfig.Endpoint(proxy.Address, proxy.Port) {
				return fail
			}
			raw, meta, e := s.Secrets.Get(ctx, proxy.Secret)
			var pair map[string]string
			if e != nil || meta["project"] != project || meta["item"] != id || json.Unmarshal(raw, &pair) != nil || pair["user"] == "" || pair["pass"] == "" {
				return fail
			}
			server["user"], server["pass"] = pair["user"], pair["pass"]
			pending = append(pending, authorized{ob, server})
		}
	}
	// Do not leave credentials in a partially validated plan on error.
	for _, v := range pending {
		v.outbound["settings"] = v.settings
	}
	return nil
}
