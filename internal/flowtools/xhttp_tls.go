package flowtools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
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
	if !validXHTTPTLS(want, domain) {
		return conflict
	}
	if !validXHTTPTLS(live, domain) && !matchesXHTTPPolicy(live, domain, nodeHTTPServerTLS(domain, "h2")) {
		return conflict
	}
	if entryPath(want) != entryPath(live) {
		return errors.New("Путь XHTTP отличается от действующего входа. Укажите действующий путь или выберите свободный TCP-порт.")
	}
	if xhttpMode(want) != xhttpMode(live) {
		return fmt.Errorf("На общем входе работает XHTTP %s, выбран %s. Выберите действующий режим или свободный TCP-порт.", xhttpMode(live), xhttpMode(want))
	}
	return nil
}

func xhttpMode(in map[string]any) string {
	ss, _ := in["streamSettings"].(map[string]any)
	xs, _ := ss["xhttpSettings"].(map[string]any)
	return stringVal(xs["mode"])
}

// Validate the same base as Apply, without authorizing future writes or
// mutating the profile that will later be used for the drift check.
func (c *remnawaveClient) checkEntryMerge(ctx context.Context, g *profileGuard, n nodeMeta, in map[string]any, port int, block string) error {
	base, err := c.entryMergeBase(ctx, g, n, in, port, block)
	if err != nil {
		return err
	}
	view := *g
	view.live.Config = base
	return checkEntryMerge(&view, n, in, port)
}

func (c *remnawaveClient) entryMergeBase(ctx context.Context, g *profileGuard, n nodeMeta, in map[string]any, port int, block string) (map[string]any, error) {
	base := g.live.Config
	if g.starter != nil || !validXHTTPTLS(in, n.Domain) || intVal(in["port"]) != port {
		return base, nil
	}
	if g.restoreSite != nil {
		return c.movedXHTTPBase(ctx, g, n, in, block)
	}
	for i, item := range sliceAny(base["inbounds"]) {
		live, _ := item.(map[string]any)
		if intVal(live["port"]) != port || !isXHTTPTLS(live) || xhttpMode(live) == xhttpMode(in) {
			continue
		}
		// A mode edit must pass all the usual checks for the same path,
		// authority, certificate and server policy.
		next := cloneMap(live)
		xs, _ := next["streamSettings"].(map[string]any)["xhttpSettings"].(map[string]any)
		if xs == nil {
			return base, nil
		}
		xs["mode"] = xhttpMode(in)
		if err := checkSharedXHTTPTLS(in, next, n.Domain); err != nil {
			return nil, fmt.Errorf("%s · %w", n.Name, err)
		}
		if !validXHTTPTLS(live, n.Domain) || !c.ownsXHTTPListener(ctx, g, n, block, live) {
			return nil, fmt.Errorf("%s · TCP/%d, XHTTP %s → %s. Не удалось подтвердить, что вход используется только этим блоком Flow. Сохраните действующий режим или выберите свободный порт.", n.Name, port, xhttpMode(live), xhttpMode(in))
		}
		copy := cloneMap(base)
		sliceAny(copy["inbounds"])[i] = next
		return copy, nil
	}
	return base, nil
}

// The profile alone can be shared. Match the current version, block and
// listener, including its previously published settings. A second consumer
// in either Axottle or Remnawave vetoes changes even for a matching tag.
func (c *remnawaveClient) ownsXHTTPListener(ctx context.Context, g *profileGuard, n nodeMeta, block string, live map[string]any) bool {
	j := c.journal
	tag := stringVal(live["tag"])
	profile := g.live.UUID
	id := findInboundUUID(g.live.Inbounds, tag)
	if j == nil || j.db == nil || j.flow == "" || block == "" || tag == "" || profile == "" || id == "" || g.pending || g.node.UUID == "" || g.node.ConfigProfile.ActiveConfigProfileUUID != profile {
		return false
	}
	ss, err := json.Marshal(live["streamSettings"])
	if err != nil {
		return false
	}
	var host string
	err = j.db.QueryRowContext(ctx, `SELECT h.resource_id
 FROM connection_bundles b
 JOIN flow_generated_resources r ON r.bundle_id=b.id AND r.version_id=b.active_version_id
 JOIN flow_generated_resources h ON h.bundle_id=b.id AND h.version_id=b.active_version_id
 JOIN node_config_contributions c ON c.bundle_id=b.id AND c.version_id=b.active_version_id
 WHERE b.project_id=$1 AND b.id=$2 AND r.resource_type='remnawave_config_profile'
 AND r.ownership='managed_by_flow_builder' AND r.resource_id=$3 AND r.metadata_json->>'node_id'=$4
 AND r.metadata_json->>'connection_id'=$5 AND r.metadata_json->>'inbound_block'=$6
 AND r.metadata_json->>'inbound_tag'=$7 AND r.metadata_json->>'inbound_uuid'=$8
 AND h.resource_type='remnawave_host' AND h.ownership='managed_by_flow_builder'
 AND h.metadata_json->>'profile_uuid'=$3 AND h.metadata_json->>'inbound_uuid'=$8
 AND h.metadata_json->>'node_id'=$4 AND h.metadata_json->>'connection_id'=$5
 AND c.node_id=$4 AND c.profile_role='entry' AND c.status='active'
 AND c.body_fragment_json#>>'{inbounds,0,tag}'=$7
 AND c.body_fragment_json#>'{inbounds,0,streamSettings}'=$9::jsonb
 AND c.body_fragment_json#>>'{inbounds,0,port}'=$10
 AND NOT EXISTS (SELECT FROM node_config_contributions p WHERE p.node_id=$4 AND p.status='active'
  AND p.bundle_id<>b.id AND p.inbound_tags_json ? $7)
 AND NOT EXISTS (SELECT FROM flow_generated_resources f JOIN connection_bundles other
  ON other.id=f.bundle_id AND other.active_version_id=f.version_id
  WHERE f.bundle_id<>b.id AND f.resource_type='remnawave_config_profile'
  AND f.resource_id=$3 AND (f.metadata_json->>'inbound_uuid'=$8 OR f.metadata_json->>'inbound_tag'=$7))`,
		j.project, j.flow, profile, n.ID, j.connection, block, tag, id, string(ss), fmt.Sprint(intVal(live["port"]))).Scan(&host)
	if err != nil || host == "" {
		return false
	}
	var nodes []remnaNode
	if c.call(ctx, "GET", "/nodes", nil, &nodes) != nil {
		return false
	}
	found := false
	for _, v := range nodes {
		if v.ConfigProfile.ActiveConfigProfileUUID != profile {
			continue
		}
		if v.UUID != g.node.UUID || found {
			return false
		}
		found = true
	}
	if !found {
		return false
	}
	hosts, err := c.listHosts(ctx)
	if err != nil {
		return false
	}
	private := injectHostPrefix(j.flow) + "r_" + strings.ToLower(sanitizeProfileSuffix(n.Name, n.ID))
	seen := false
	for _, h := range hosts {
		if h.Inbound.InboundUUID != id && h.UUID != host {
			continue
		}
		if h.Inbound.ProfileUUID != profile || h.Inbound.InboundUUID != id || h.VlessRouteID == nil || *h.VlessRouteID != flowVlessRouteID(j.flow) {
			return false
		}
		if h.UUID == host && !h.IsHidden {
			seen = true
			continue
		}
		if !h.IsHidden || h.Remark != private || h.TemplateUUID != "" {
			return false
		}
	}
	return seen
}
