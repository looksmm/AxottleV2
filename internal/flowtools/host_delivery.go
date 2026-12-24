package flowtools

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Keep only the fields used for this Apply. An acknowledgement with a UUID
// alone does not establish that Remnawave replaced a previous override.
type hostDelivery struct {
	before        map[string]remnaHostSummary
	transportHost map[string]string
	expected      map[string]hostExpectation
	retire        []string
}

type hostExpectation struct {
	profile, inbound, address, sni, host, template, remark string
	port                                                   int
	hidden                                                 bool
	pathless                                               bool
}

func newHostDelivery(hosts []remnaHostSummary) *hostDelivery {
	d := &hostDelivery{before: map[string]remnaHostSummary{}, transportHost: map[string]string{}, expected: map[string]hostExpectation{}}
	for _, h := range hosts {
		if h.UUID != "" {
			d.before[h.UUID] = h
		}
	}
	return d
}

func entrySNI(in map[string]any, fallback string) string {
	ss, _ := in["streamSettings"].(map[string]any)
	if transportName(ss, "security") == "reality" {
		rs, _ := ss["realitySettings"].(map[string]any)
		if names, ok := rs["serverNames"].([]string); ok && len(names) != 0 {
			return firstNonEmpty(names[0], fallback)
		}
		return firstNonEmpty(firstSliceString(rs["serverNames"]), fallback)
	}
	return fallback
}

func entryTransportHost(in map[string]any) string {
	ss, _ := in["streamSettings"].(map[string]any)
	network := transportName(ss, "network")
	switch network {
	case "xhttp", "splithttp", "httpupgrade":
		for _, k := range entrySettingsKeys(network) {
			opts, _ := ss[k].(map[string]any)
			if host := strings.TrimSpace(stringVal(opts["host"])); host != "" {
				return host
			}
		}
	}
	return ""
}

func (d *hostDelivery) setTransport(id string, p hostUpsertParams, payload map[string]any) {
	if _, explicit := payload["host"]; explicit {
		return // WS, direct TLS, CDN and Hysteria own these fields.
	}
	old := d.before[id]
	// PATCH retains omitted fields. Clear old HTTP overrides on reused
	// hosts, leaving a new TCP or gRPC host free of both fields.
	if p.pathless() && old.Path != "" {
		payload["path"] = nil
	}
	if (p.pathless() || p.Network == "httpupgrade") && old.Extra != nil {
		payload["xhttpExtraParams"] = nil
	}
	// WS always mirrors SNI, and TLS/CDN mirror the address. A distinct
	// operator override is left untouched unless the graph specifies a Host.
	managed := old.Host != "" && (strings.EqualFold(old.Host, old.SNI) || strings.EqualFold(old.Host, old.Address))
	if host := d.transportHost[p.InboundUUID]; host != "" {
		payload["host"] = host
	} else if managed {
		payload["host"] = nil
	}
	if managed && (string(old.ALPN) == `"http/1.1"` || string(old.ALPN) == `"h2"`) {
		payload["alpn"] = nil
	}
}

func (p hostUpsertParams) pathless() bool {
	return p.Network == "raw" || p.Network == "tcp" || p.Network == "grpc"
}

func (c *remnawaveClient) trackDelivery(id string, p hostUpsertParams, payload map[string]any) (string, error) {
	if c.delivery == nil {
		return id, nil
	}
	if _, duplicate := c.delivery.expected[id]; duplicate || id == "" || p.ProfileUUID == "" || p.InboundUUID == "" {
		return "", errors.New("Не удалось однозначно определить запись Host и её вход. Проверьте привязки в Remnawave.")
	}
	requested, present := payload["host"]
	host := stringVal(requested)
	if !present {
		host = c.delivery.before[id].Host
	}
	c.delivery.expected[id] = hostExpectation{
		profile: p.ProfileUUID, inbound: p.InboundUUID, address: p.Address, port: p.Port,
		sni: stringVal(payload["sni"]), host: host, hidden: p.IsHidden, template: p.XrayJSONTemplateUUID, remark: p.Remark, pathless: p.pathless(),
	}
	return id, nil
}

func (c *remnawaveClient) verifyDelivery(ctx context.Context) error {
	if c.delivery == nil {
		return nil
	}
	hosts, err := c.listHosts(ctx)
	if err != nil {
		return errors.New("Не удалось перечитать Host после записи. Сверьте результат в Remnawave.")
	}
	return c.delivery.verify(hosts)
}

func (d *hostDelivery) verify(hosts []remnaHostSummary) error {
	seen := map[string]bool{}
	for _, h := range hosts {
		want, ok := d.expected[h.UUID]
		if !ok {
			continue
		}
		field := ""
		switch {
		case seen[h.UUID]:
			field = "UUID"
		case h.IsDisabled || h.IsHidden != want.hidden:
			field = "visibility"
		case h.Inbound.ProfileUUID != want.profile:
			field = "profile"
		case h.Inbound.InboundUUID != want.inbound:
			field = "inbound"
		case h.Address != want.address:
			field = "address"
		case h.Port != want.port:
			field = "port"
		case h.SNI != want.sni:
			field = "sni"
		case h.Host != want.host:
			field = "host"
		case want.pathless && h.Path != "":
			field = "path"
		case want.pathless && len(h.Extra) != 0:
			field = "xhttpExtraParams"
		case !want.hidden && h.TemplateUUID != want.template:
			field = "xrayJsonTemplateUuid"
		case want.hidden && h.Remark != want.remark:
			field = "remark"
		}
		if field != "" {
			return fmt.Errorf("Remnawave не подтвердил поле %s записи Host. Проверьте результат перед повтором.", field)
		}
		seen[h.UUID] = true
	}
	if len(seen) == 0 || len(seen) != len(d.expected) {
		return errors.New("Remnawave вернул неполный список управляемых Host. Сверьте результат перед повтором.")
	}
	return nil
}
