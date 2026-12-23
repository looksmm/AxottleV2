package flowtools

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quic-go/quic-go"
)

var errUDPReverted = errors.New("Предыдущая привязка восстановлена. Хост не опубликован")

type udpRule struct{ To, From, Action, Number string }
type udpFirewall struct {
	Enabled *bool
	Rules   []udpRule
}

func (r udpRule) permits(port int) bool {
	dest := strings.TrimSpace(strings.TrimSuffix(r.To, "(v6)"))
	return (dest == strconv.Itoa(port)+"/udp" || dest == strconv.Itoa(port)) && strings.TrimSpace(strings.TrimSuffix(r.From, "(v6)")) == "Anywhere" && r.Action == "ALLOW IN"
}

func (s *LocalReality) udpStatus(r *http.Request, read Reader, g cascadeGrant) (udpFirewall, error) {
	var state udpFirewall
	err := s.ufwTask(r, read, g, "status", map[string]any{}, &state)
	if err == nil && state.Enabled == nil {
		err = errors.New("Агент не подтвердил состояние UFW")
	}
	return state, err
}

// Only undo an exact, freshly verified addition. Never remove an existing
// grant or trust a stale UFW rule number after another administrator's edit.
func addedUDP(before, after []udpRule, port int) ([]int, error) {
	var added []int
	j := 0
	for i, r := range after {
		if j < len(before) && r.To == before[j].To && r.From == before[j].From && r.Action == before[j].Action {
			j++
			continue
		}
		if !r.permits(port) || !strings.HasPrefix(r.To, strconv.Itoa(port)+"/udp") || r.Number != strconv.Itoa(i+1) {
			return nil, errors.New("Правила UFW изменились, удаление остановлено")
		}
		added = append(added, i+1)
	}
	if j != len(before) || len(added) > 2 {
		return nil, errors.New("Список UFW изменился, проверьте его вручную")
	}
	return added, nil
}

func (s *LocalReality) undoUDP(r *http.Request, read Reader, g cascadeGrant, old udpFirewall) error {
	for i := 0; i <= 2; i++ {
		cur, e := s.udpStatus(r, read, g)
		if e != nil {
			return e
		}
		if !*cur.Enabled {
			return errors.New("Состояние UFW изменилось")
		}
		diff, e := addedUDP(old.Rules, cur.Rules, g.Port)
		if e != nil || len(diff) == 0 {
			return e
		}
		if i == 2 {
			break
		}
		if e = s.ufwTask(r, read, g, "delete_rule", map[string]any{"action": "delete_rule", "rule_number": diff[len(diff)-1], "protected_ports": []int{22}, "confirmed": true}, nil); e != nil {
			return e
		}
	}
	return errors.New("Не удалось подтвердить откат UFW")
}

func (rw *remnawaveClient) restoreBoundProfile(ctx context.Context, before, after profileGuard) error {
	drift := errors.New("Не удалось безопасно восстановить профиль. Сверьте его с Remnawave")
	n, e := rw.getNode(ctx, after.node.UUID)
	if e != nil || !sameBinding(n, after.node) {
		return drift
	}
	live, e := rw.getConfigProfile(ctx, after.live.UUID)
	if e != nil || live.UUID != after.live.UUID || !reflect.DeepEqual(live.Config, after.live.Config) {
		return drift
	}
	old := before.node.ConfigProfile.ActiveConfigProfileUUID
	if old == "" {
		return drift
	}
	if !sameBinding(before.node, n) {
		ids := inboundIDs(before.node)
		if ids == nil {
			ids = []string{}
		}
		_ = rw.patchNodeProfile(ctx, n.UUID, old, ids)
		n, e = rw.getNode(ctx, n.UUID)
		if e != nil || !sameBinding(n, before.node) {
			return drift
		}
	}
	if before.live.UUID == "" {
		// Do not delete a newly created profile that might now be bound elsewhere.
		restored := errors.New("Привязка возвращена. Проверьте созданный профиль без активных входов")
		if rw.journal != nil && after.pending && before.starter != nil {
			return errors.Join(restored, rw.journal.forgetReverted(ctx, after))
		}
		return restored
	}
	live, e = rw.getConfigProfile(ctx, after.live.UUID)
	if e != nil || live.UUID != old || !reflect.DeepEqual(live.Config, after.live.Config) {
		return drift
	}
	if !reflect.DeepEqual(live.Config, before.live.Config) {
		if _, e = rw.patchConfigProfile(ctx, old, before.live.Config); e != nil {
			return drift
		}
	}
	live, e = rw.getConfigProfile(ctx, old)
	if e != nil || live.UUID != old || !reflect.DeepEqual(live.Config, before.live.Config) {
		return drift
	}
	n, e = rw.getNode(ctx, n.UUID)
	if e != nil || !sameBinding(n, before.node) {
		return drift
	}
	return nil
}

// Authenticate the new UDP listener with the node certificate, independently
// of TCP 443. Only contact the bound node's public IP, never a draft target.
func checkQUIC(ctx context.Context, n nodeMeta, port int) error {
	addr := publicHost(n.IP)
	if !addr.IsValid() || !validUDPPort(port) || n.Domain == "" {
		return errors.New("Нужны публичный IP и домен ноды")
	}
	ctx, cancel := context.WithTimeout(ctx, 16*time.Second)
	defer cancel()
	for attempt := 0; attempt < 3; attempt++ {
		c, e := quic.DialAddr(ctx, net.JoinHostPort(addr.String(), strconv.Itoa(port)), &tls.Config{ServerName: n.Domain, MinVersion: tls.VersionTLS13, NextProtos: []string{"h3"}}, &quic.Config{HandshakeIdleTimeout: 2300 * time.Millisecond})
		if e == nil {
			state := c.ConnectionState().TLS
			_ = c.CloseWithError(0, "")
			if state.NegotiatedProtocol == "h3" && len(state.VerifiedChains) > 0 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(750 * time.Millisecond):
		}
	}
	return fmt.Errorf("Не удалось установить QUIC с %s на UDP/%d. Проверьте сертификат и доступность UDP с панели", n.Name, port)
}

// A profile PATCH can reach the node before its active-inbounds PATCH.
// Remnawave hashes the base profile before filtering active inbounds. With no
// users on a new listener, its second update may skip the Xray reload.
func (rw *remnawaveClient) reloadBoundListener(ctx context.Context, after profileGuard, tag string) error {
	if !rw.unchangedListener(ctx, after, tag) {
		return errors.New("Назначение или профиль изменились. Перезапуск Xray отменён")
	}
	return rw.call(ctx, http.MethodPost, "/nodes/"+after.node.UUID+"/actions/restart", map[string]any{"forceRestart": true}, nil)
}

func (rw *remnawaveClient) unchangedListener(ctx context.Context, after profileGuard, tag string) bool {
	id := findInboundUUID(after.live.Inbounds, tag)
	if id == "" || !slices.Contains(inboundIDs(after.node), id) || after.node.UUID == "" || after.node.ConfigProfile.ActiveConfigProfileUUID != after.live.UUID {
		return false
	}
	live, e := rw.getConfigProfile(ctx, after.live.UUID)
	if e != nil || live.UUID != after.live.UUID || !reflect.DeepEqual(live.Config, after.live.Config) || findInboundUUID(live.Inbounds, tag) != id {
		return false
	}
	n, e := rw.getNode(ctx, after.node.UUID)
	return e == nil && sameBinding(n, after.node)
}

// Four consecutive free readings permit one reload of this node alone.
// An unknown port or a different owner is never evidence of a stale binding.
func waitForUDP(ctx context.Context, port int, inspect func() (portInspectState, bool), reload func() error) error {
	return waitForListener(ctx, "UDP", port, inspect, reload)
}
func waitForListener(ctx context.Context, protocol string, port int, inspect func() (portInspectState, bool), reload func() error) error {
	for attempt := 1; attempt <= 12; attempt++ {
		if e := ctx.Err(); e != nil {
			return e
		}
		st, ok := inspect()
		if ok && st.OwnedByXray {
			return nil
		}
		if !ok || !st.Free || st.OccupiedByOther {
			break
		}
		if attempt == 4 {
			if e := reload(); e != nil {
				return e
			}
		}
		if attempt < 12 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}
	return fmt.Errorf("Агент не подтвердил запуск Xray на %s/%d", protocol, port)
}

func (s *LocalReality) checkHysteria(r *http.Request, read Reader, rw *remnawaveClient, before profileGuard, after *profileGuard, n nodeMeta, port int, tag string) error {
	g := cascadeGrant{Node: n.ID, Name: n.Name, Port: port}
	var old udpFirewall
	opened := false
	verify := func() error {
		cfg, e := rw.getConfigProfile(r.Context(), after.live.UUID)
		if e != nil || cfg.UUID != after.live.UUID || !reflect.DeepEqual(cfg.Config, after.live.Config) || findInboundUUID(cfg.Inbounds, tag) == "" {
			return errors.New("Remnawave не подтвердил настройки Hysteria2")
		}
		confirmed := false
		for _, item := range sliceAny(cfg.Config["inbounds"]) {
			in := cloneMap(item)
			if stringVal(in["tag"]) == tag && isHysteria(in) && intVal(in["port"]) == port {
				confirmed = true
			}
		}
		if !confirmed {
			return errors.New("Вход Hysteria2 в Remnawave не совпадает с планом")
		}
		waitCtx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		e = waitForUDP(waitCtx, port, func() (portInspectState, bool) {
			st, ok := s.inspectPorts(r.WithContext(waitCtx), read, n.ID, []int{port}, "udp")[port]
			return st, ok
		}, func() error { return rw.reloadBoundListener(waitCtx, *after, tag) })
		if e != nil {
			return e
		}
		old, e = s.udpStatus(r, read, g)
		if e != nil {
			return e
		}
		allowed := func(rule udpRule) bool { return rule.permits(port) && !strings.Contains(rule.From, "(v6)") }
		if *old.Enabled && !slices.ContainsFunc(old.Rules, allowed) {
			payload := map[string]any{"action": "allow_port", "direction": "in", "protocol": "udp", "port": port, "source": "any", "destination": "any", "protected_ports": []int{22}, "confirmed": true}
			if e = s.ufwTask(r, read, g, "apply_rule", payload, nil); e != nil {
				return e
			}
			opened = true
			next, e := s.udpStatus(r, read, g)
			if e != nil || !*next.Enabled || !slices.ContainsFunc(next.Rules, allowed) {
				return errors.New("UFW не подтвердил входящее правило UDP")
			}
		}
		return checkQUIC(r.Context(), n, port)
	}
	if e := verify(); e != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 60*time.Second)
		defer cancel()
		var ufwErr error
		if opened {
			ufwErr = s.undoUDP(r.WithContext(ctx), read, g, old)
		}
		if rollback := errors.Join(ufwErr, rw.restoreBoundProfile(ctx, before, *after)); rollback != nil {
			return errors.Join(e, rollback)
		}
		return errors.Join(e, errUDPReverted)
	}
	return nil
}
