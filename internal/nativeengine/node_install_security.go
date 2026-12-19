package nativeengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// Ports come from the selected profile on the project connection, never
// from a client-supplied list of firewall rules.
type setupInbound struct {
	UUID, Tag, Type, Network string
	Port                     json.Number
	RawInbound               json.RawMessage
}
type setupPort struct {
	Port     uint16 `json:"port"`
	Protocol string `json:"protocol"`
}

func (in setupInbound) ports() ([]setupPort, error) {
	var raw struct {
		Listen, Protocol string
		Port             json.Number
		Settings         struct{ Network string }
		StreamSettings   struct{ Network string }
	}
	errInvalid := fmt.Errorf("Для входа %q не удалось определить порт или транспорт. Проверьте профиль либо настройте UFW вручную.", in.Tag)
	if len(in.RawInbound) > 0 && json.Unmarshal(in.RawInbound, &raw) != nil {
		return nil, errInvalid
	}
	if raw.Listen != "" && raw.Listen != "*" && raw.Listen != "0.0.0.0" && raw.Listen != "::" && raw.Listen != "[::]" {
		ip, err := netip.ParseAddr(strings.Trim(raw.Listen, "[]"))
		if err != nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() {
			return nil, nil
		}
	}
	if raw.Port == "" {
		raw.Port = in.Port
	}
	port, err := raw.Port.Int64()
	if err != nil || port < 1 || port > 65535 || in.Port != "" && in.Port != raw.Port {
		return nil, errInvalid
	}
	if raw.Protocol == "" {
		raw.Protocol = in.Type
	}
	if raw.StreamSettings.Network == "" {
		raw.StreamSettings.Network = in.Network
	}
	tcp, udp := setupPort{uint16(port), "tcp"}, setupPort{uint16(port), "udp"}
	switch strings.ToLower(raw.Protocol) {
	case "shadowsocks":
		switch strings.ToLower(raw.Settings.Network) {
		case "tcp":
			return []setupPort{tcp}, nil
		case "udp":
			return []setupPort{udp}, nil
		case "", "tcp,udp", "udp,tcp":
			return []setupPort{tcp, udp}, nil
		default:
			return nil, errInvalid
		}
	case "hysteria", "hysteria2", "hy2", "wireguard", "tuic":
		return []setupPort{udp}, nil
	case "vless", "vmess", "trojan":
		switch strings.ToLower(raw.StreamSettings.Network) {
		case "quic", "kcp", "mkcp", "hysteria", "hysteria2", "udp":
			return []setupPort{udp}, nil
		case "", "tcp", "raw", "ws", "websocket", "xhttp", "splithttp", "http", "h2", "httpupgrade", "grpc":
			return []setupPort{tcp}, nil
		}
	}
	return nil, errInvalid
}
func (j *setupJob) setupUFW(ctx context.Context) error {
	res, err := j.task(ctx, "ufw.bootstrap", map[string]any{
		"api_sources": j.q.APIFrom, "ssh_sources": j.q.SSHFrom, "confirmed": true, "ssh_port": j.q.Port, "node_port": j.q.NodePort,
		"http": j.q.Cert == "auto_issue", "https": j.q.Inkdown || j.q.CDN != "", "inbounds": j.ports,
	}, "")
	if err != nil {
		return err
	}
	if res["active"] != true {
		return errors.New("Агент не подтвердил активную фильтрацию UFW. Проверьте правила в карточке ноды.")
	}
	if res["existing"] == true {
		return nil
	}
	if j.client != nil {
		// Recheck the SSH host key over a fresh connection without credentials.
		_, pin, err := j.api.install.connect(ctx, j.q.setupSSH, true)
		if err != nil || pin != j.q.Fingerprint {
			return errors.New("UFW включён, но повторная проверка SSH не подтвердила ключ сервера. Проверьте правило для порта SSH.")
		}
	}
	return nil
}
func (j *setupJob) setupSite(ctx context.Context) error {
	if _, err := j.task(ctx, "netaddr.inventory", map[string]any{"reason": "site_publish"}, ""); err != nil {
		return err
	}
	v, err := j.api.siteReadiness(ctx, j.node)
	if err != nil || !v.CanEnable || v.LocalTLS || v.agent != j.agent || v.project != j.project || v.Domain != j.q.Domain {
		return errors.New("Проверьте адреса, агента и TLS ноды перед публикацией Inkdown.")
	}
	var template string
	if err = j.api.db.QueryRowContext(ctx, "SELECT id FROM decoy_site_templates WHERE slug='inkdown' AND status IN ('active','available') ORDER BY id LIMIT 1").Scan(&template); err != nil {
		return errSiteBundle
	}
	task, err := j.api.scheduleSite(ctx, v, template, j.op.Username)
	if err != nil {
		return errors.New("Не удалось запланировать установку Inkdown. Проверьте шаблон и журнал агента.")
	}
	if _, _, _, err = j.api.waitAgentTask(ctx, j.node, task, 6*time.Minute); err != nil {
		return fmt.Errorf("Проверьте задачу установки Inkdown %s.", task)
	}
	publish, cancel := context.WithTimeout(ctx, 7*time.Minute)
	defer cancel()
	state := j.api.publishNativeSite(j.siteRequest.WithContext(publish), j.node, task, true)
	if state != "verified" && state != "verification_limited" {
		return fmt.Errorf("Файлы Inkdown установлены. Публикация HTTPS не подтверждена (%s). Откройте SelfSteal в карточке ноды.", state)
	}
	return nil
}

// A reserve node may have been set up months ago. Only open additional
// ports when the operator explicitly requests this at registration.
func (j *setupJob) allowStandbyInbounds(ctx context.Context) error {
	res, err := j.task(ctx, "ufw.status", map[string]any{"reason": "standby"}, "")
	if err != nil || res["enabled"] != true {
		return errors.New("Для добавления правил требуется активный UFW. Проверьте состояние в карточке ноды.")
	}
	seen := map[setupPort]bool{}
	for _, p := range j.ports {
		if seen[p] {
			continue
		}
		seen[p] = true
		out, err := j.task(ctx, "ufw.apply_rule", map[string]any{"action": "allow_port", "direction": "in", "confirmed": true, "port": p.Port, "protocol": p.Protocol}, "")
		if err != nil || out["applied"] != true {
			return fmt.Errorf("Не удалось подтвердить правило %d/%s. Проверьте настройки UFW.", p.Port, p.Protocol)
		}
	}
	return nil
}
