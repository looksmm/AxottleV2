package flowtools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// A reviewed move of an existing, exclusively owned XHTTP listener. Keep
// the same tag and inbound UUID so published hosts and squads stay attached.
type siteReturn struct {
	Node    string        `json:"node"`
	Profile string        `json:"profile"`
	Inbound string        `json:"inbound"`
	Tag     string        `json:"tag"`
	Port    int           `json:"port"`
	Version string        `json:"version"`
	Digest  string        `json:"digest"`
	Site    flowSiteState `json:"site"`
}

func (s *LocalReality) reviewSiteReturn(r *http.Request, read Reader, p *compiledPlanDoc, g *profileGuard, in map[string]any) (*siteReturn, error) {
	n := g.meta
	port := intVal(in["port"])
	if g.starter != nil || port == 443 || !validXHTTPTLS(in, n.Domain) {
		return nil, nil
	}
	tag := stringVal(in["tag"])
	for _, raw := range sliceAny(g.live.Config["inbounds"]) {
		live := cloneMap(raw)
		if live["tag"] != tag || intVal(live["port"]) != 443 || !isXHTTPTLS(live) {
			continue
		}
		if p.Compiler != "direct-go" || !directStarter(p, n, in).present() || !firstEntryAllowed(r, read) || port == 8443 {
			return nil, errors.New("Для возврата HTTPS нужен отдельный прямой вход, свободный порт вне 443 и 8443 и права на управление сайтом.")
		}
		move := &siteReturn{Node: n.ID, Profile: g.live.UUID, Inbound: findInboundUUID(g.live.Inbounds, tag), Tag: tag, Port: port}
		err := s.Database.QueryRowContext(r.Context(), `SELECT metadata_json->>'active_version',coalesce(metadata_json->>'native_index_sha256','')
 FROM decoy_site_deployments WHERE node_id=$1 AND lower(domain)=lower($2) AND enabled
 AND deploy_status IN ('installed','deployed','verified','verification_limited')
 ORDER BY updated_at DESC,id LIMIT 1`, n.ID, n.Domain).Scan(&move.Version, &move.Digest)
		if err != nil || move.Version == "" || move.Inbound == "" {
			return nil, fmt.Errorf("%s · не удалось подтвердить публикацию сайта для возврата TCP/443", n.Name)
		}
		move.Site, err = s.siteOperation(r, read, n, move.Version, flowSiteState{}, "flow_check")
		if err != nil || move.Site.Mode != "local" {
			return nil, fmt.Errorf("%s · агент не подтвердил локальный сайт на 127.0.0.1:8443", n.Name)
		}
		return move, nil
	}
	return nil, nil
}

// Use a copy for merging. saveBoundProfile must still see the original
// profile when checking for drift just before the write.
func (c *remnawaveClient) movedXHTTPBase(ctx context.Context, g *profileGuard, n nodeMeta, in map[string]any, block string) (map[string]any, error) {
	m := g.restoreSite
	conflict := errors.New("Не удалось подтвердить отдельный вход XHTTP на TCP/443. Проверьте владельца профиля, хосты и новый порт.")
	if m.Node != n.ID || m.Profile != g.live.UUID || m.Tag != in["tag"] || m.Inbound != findInboundUUID(g.live.Inbounds, m.Tag) || m.Port != intVal(in["port"]) {
		return nil, conflict
	}
	base := cloneMap(g.live.Config)
	moved := false
	for _, raw := range sliceAny(base["inbounds"]) {
		live, _ := raw.(map[string]any)
		if udpInbound(live) {
			continue
		}
		port := intVal(live["port"])
		if port == m.Port || port == 443 && live["tag"] != m.Tag {
			return nil, conflict
		}
		if live["tag"] != m.Tag {
			continue
		}
		if moved || port != 443 || normalizeListen(stringVal(live["listen"])) != "0.0.0.0" ||
			checkSharedXHTTPTLS(in, live, n.Domain) != nil || !c.ownsXHTTPListener(ctx, g, n, block, live) {
			return nil, conflict
		}
		live["port"] = m.Port
		moved = true
	}
	if !moved {
		return nil, conflict
	}
	return base, nil
}

func (s *LocalReality) moveEntryOffHTTPS(r *http.Request, read Reader, rw *remnawaveClient, g *profileGuard, name string, config map[string]any, tag string) (remnaConfigProfile, error) {
	m, n, before := *g.restoreSite, g.meta, *g
	var zero remnaConfigProfile
	if tag != m.Tag || !unclaimed(s.inspectNodePorts(r, read, n.ID, []int{m.Port})[m.Port]) {
		return zero, errors.New("Перед переносом вход или порт изменился.")
	}
	current, err := s.siteOperation(r, read, n, m.Version, flowSiteState{}, "flow_check")
	if err != nil || current != m.Site {
		return zero, errors.New("Перед переносом изменилась конфигурация сайта.")
	}
	saved, err := rw.saveBoundProfile(r.Context(), g, name, config)
	if err != nil {
		return zero, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	req := r.WithContext(ctx)
	err = waitForListener(ctx, "TCP", m.Port, func() (portInspectState, bool) {
		v, ok := s.inspectNodePorts(req, read, n.ID, []int{m.Port})[m.Port]
		return v, ok
	}, func() error { return rw.reloadBoundListener(ctx, *g, tag) })
	if err == nil {
		err = s.waitFree443(req, read, n)
	}
	var restored flowSiteState
	if err == nil {
		restored, err = s.siteOperation(req, read, n, m.Version, m.Site, "flow_restore")
		if err == nil && restored.Mode != "staged" {
			err = errors.New("Nginx не подтвердил возврат TCP/443.")
		}
	}
	if err == nil {
		err = s.confirmSite(ctx, n, m.Digest)
	}
	if err == nil {
		return saved, nil
	}
	// A lost restore response may mean Nginx already owns 443. Only undo
	// the exact change we observed and never put Xray on top of it.
	recovery, stop := context.WithTimeout(context.WithoutCancel(r.Context()), 60*time.Second)
	defer stop()
	req = r.WithContext(recovery)
	if !rw.unchangedListener(recovery, *g, tag) {
		return zero, errors.Join(err, errors.New("Профиль изменился. Откат сайта остановлен."))
	}
	state, e := s.siteOperation(req, read, n, m.Version, flowSiteState{}, "flow_check")
	if e == nil && state == restored && restored.Mode == "staged" {
		state, e = s.siteOperation(req, read, n, m.Version, state, "flow_release")
	}
	if e != nil || state != m.Site || s.waitFree443(req, read, n) != nil {
		return zero, errors.Join(err, errors.New("Автоматический откат остановлен. Проверьте конфигурацию сайта и владельца TCP/443."))
	}
	return zero, errors.Join(err, rw.restoreBoundProfile(recovery, before, *g))
}

// A restart can leave the reviewed port live before Nginx or the hosts
// have been updated. Recheck the binding and finish only that same move.
func (s *LocalReality) resumeSiteReturn(r *http.Request, read Reader, m siteReturn, g *profileGuard, tag string, port int) error {
	n := g.meta
	if n.ID != m.Node || tag != m.Tag || port != m.Port || m.Profile != g.live.UUID ||
		m.Inbound != findInboundUUID(g.live.Inbounds, tag) || !firstEntryAllowed(r, read) {
		return errors.New("Не удалось подтвердить предыдущий перенос XHTTP.")
	}
	state, err := s.siteOperation(r, read, n, m.Version, flowSiteState{}, "flow_check")
	if err != nil {
		return err
	}
	if state == m.Site && state.Mode == "local" {
		if err = s.waitFree443(r, read, n); err != nil {
			return err
		}
		state, err = s.siteOperation(r, read, n, m.Version, state, "flow_restore")
	}
	if err != nil || state.Mode != "staged" && state.Mode != "public" {
		return errors.New("Проверьте конфигурацию Nginx перед продолжением переноса XHTTP.")
	}
	return s.confirmSite(r.Context(), n, m.Digest)
}
