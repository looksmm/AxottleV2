package flowtools

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-sdk/agenttasks"
	"github.com/looksmm/AxottleV2/internal/sitehealth"
)

type flowSiteState struct {
	Mode         string `json:"flow_mode"`
	Revision     string `json:"revision"`
	LegacyPublic bool   `json:"legacy_public,omitempty"`
}

// Only the location of an explicit conflict belongs in the managed-site
// response. Never forward a directive, command output or joined rollback error.
var nginxConflictMessage = regexp.MustCompile(`^(?:normalize (?:local step 1|(?:public|staged) step [1-3]): )?Nginx port 8443 conflict in (/(?:etc/nginx|usr/share/nginx|etc/letsencrypt)/[a-zA-Z0-9_@.+/-]{1,384}):([1-9][0-9]{0,6})$`)

func nginxConflictLocation(msg string) string {
	m := nginxConflictMessage.FindStringSubmatch(msg)
	if m == nil || path.Clean(m[1]) != m[1] {
		return ""
	}
	return m[1] + ":" + m[2]
}

func (s *LocalReality) siteOperation(r *http.Request, read Reader, n nodeMeta, version string, previous flowSiteState, action string) (flowSiteState, error) {
	path := "/etc/nginx/conf.d/axottle-decoy-domain-" + strings.ReplaceAll(n.Domain, ".", "-") + ".conf"
	payload := map[string]any{"service": "nginx.service", "path": path, "version": version, "action": action, "revision": previous.Revision, "deadline": time.Now().Add(45 * time.Second).Unix()}
	var out struct {
		flowSiteState
		Path           string
		Valid, Applied bool
	}
	req := r.WithContext(agenttasks.WithFlowSite(r.Context()))
	err := s.nodeTask(req, read, cascadeGrant{Node: n.ID, Name: n.Name}, "webserver.config", payload, &out)
	if err != nil {
		return flowSiteState{}, fmt.Errorf("Операция с сайтом SelfSteal не выполнена. %w", err)
	}
	if out.Path != path || len(out.Revision) != 64 || !out.Valid || action != "flow_check" && !out.Applied {
		return flowSiteState{}, errors.New("не удалось подтвердить конфигурацию сайта")
	}
	if out.LegacyPublic && (action != "flow_check" || out.Mode != "public" && out.Mode != "staged") {
		return flowSiteState{}, errors.New("противоречивый режим публичного сайта")
	}
	switch out.Mode {
	case "public", "local", "staged", "plain":
		return out.flowSiteState, nil
	}
	return flowSiteState{}, errors.New("неизвестный режим сайта")
}

func (s *LocalReality) checkSitePort(r *http.Request, read Reader, n nodeMeta, x firstEntry, ports map[int]portInspectState) error {
	st, e := s.siteOperation(r, read, n, x.Version, flowSiteState{}, "flow_check")
	if e != nil {
		return e
	}
	if st != x.Site {
		return fmt.Errorf("%s · сайт изменился. Пересоберите план", n.Name)
	}
	p, ok := ports[443]
	if !ok || p.OwnedByXray || ((st.Mode == "public" || st.Mode == "staged") && !p.OccupiedByOther) || ((st.Mode == "local" || st.Mode == "plain") && !p.Free) {
		return fmt.Errorf("%s · состояние TCP/443 не соответствует плану. Проверьте владельца порта", n.Name)
	}
	return nil
}

func (g *profileGuard) canReplace(config map[string]any) bool {
	if g.starter == nil || g.live.UUID != "" || !g.starter.matches(g.node) {
		return false
	}
	ins := sliceAny(config["inbounds"])
	if g.starter.CDN {
		return !g.starter.Transit && len(ins) == 1 && g.meta.acceptsCDN(cloneMap(ins[0]))
	}
	if g.starter.Transit {
		// A transit-only node keeps its site and does not hand off TCP/443.
		for _, raw := range ins {
			in := cloneMap(raw)
			if !isExitManagedInboundTag(stringVal(in["tag"])) || in["protocol"] != "vless" || intVal(in["port"]) <= 0 || intVal(in["port"]) == 443 || intVal(in["port"]) == 1234 {
				return false
			}
		}
		return len(ins) > 0
	}
	return g.beforeBind != nil && g.canStage(config)
}

func unclaimed(p portInspectState) bool { return p.Free && !p.OwnedByXray && !p.OccupiedByOther }

func (g *profileGuard) canStage(config map[string]any) bool {
	ins := sliceAny(config["inbounds"])
	if len(ins) != 1 {
		return false
	}
	in := cloneMap(ins[0])
	if x := g.starter; x.Direct.present() {
		return !x.CDN && !x.Transit && x.Direct == directSignature(in, g.meta) && !x.movesSite(in) && x.Site == (flowSiteState{})
	}
	if realityTargetOf(in) != localSiteTarget || !strings.HasPrefix(stringVal(in["tag"]), "entry-") {
		return false
	}
	setRealityTarget(in, g.meta.Domain+":443")
	return ownSiteEntry(in, g.meta)
}

func (s *LocalReality) waitFree443(r *http.Request, read Reader, n nodeMeta) error {
	for i := 0; i < 5; i++ {
		if i > 0 {
			select {
			case <-r.Context().Done():
				return r.Context().Err()
			case <-time.After(500 * time.Millisecond):
			}
		}
		st, ok := s.inspectNodePorts(r, read, n.ID, []int{443})[443]
		if ok && st.Free {
			return nil
		}
	}
	return fmt.Errorf("%s · агент не подтвердил освобождение TCP/443", n.Name)
}

// Verify the second listener while the public one is still up. Do not
// release 443 until the new independent profile is ready for binding.
func (s *LocalReality) saveEntryProfile(r *http.Request, read Reader, rw *remnawaveClient, g *profileGuard, name string, config map[string]any, tag string) (remnaConfigProfile, error) {
	ctx := r.Context()
	// Check before staging or releasing the site's listener.
	if err := g.checkSiteHeaders(config); err != nil {
		return remnaConfigProfile{}, err
	}
	if g.restoreSite != nil {
		return s.moveEntryOffHTTPS(r, read, rw, g, name, config, tag)
	}
	if g.starter == nil || g.starter.CDN {
		return rw.saveBoundProfile(ctx, g, name, config)
	}
	old, x, n := *g, *g.starter, g.meta
	var zero remnaConfigProfile
	var state flowSiteState
	released := false
	port := 443
	confirm := func() error {
		current, e := rw.getNode(ctx, old.node.UUID)
		if e != nil || !sameBinding(current, old.node) {
			return errors.New("назначение ноды изменилось до переключения")
		}
		return nil
	}
	if ins := sliceAny(config["inbounds"]); x.Direct.present() && len(ins) == 1 {
		if in := cloneMap(ins[0]); x.movesSite(in) {
			return zero, errors.New(siteConflict(n, in))
		}
	}
	if !g.canStage(config) {
		return zero, errors.New("Вход изменился после проверки плана.")
	}
	in := cloneMap(sliceAny(config["inbounds"])[0])
	if x.Direct.present() {
		port = intVal(in["port"])
		proto := "tcp"
		if isHysteria(in) {
			proto = "udp"
		}
		g.beforeBind = func() error {
			if !unclaimed(s.inspectPorts(r, read, n.ID, []int{port}, proto)[port]) {
				return fmt.Errorf("%s · порт %s/%d занят или не проверен", n.Name, proto, port)
			}
			return confirm()
		}
		// UDP has its own listener check, UFW transaction and rollback.
		if isHysteria(in) {
			return rw.saveBoundProfile(ctx, g, name, config)
		}
	} else {
		var e error
		state, e = s.siteOperation(r, read, n, x.Version, x.Site, "flow_stage")
		if e != nil {
			return zero, e
		}
		public := x.Site.Mode == "public" || x.Site.Mode == "staged"
		if public && state.Mode != "staged" || !public && state.Mode != "local" {
			return zero, errors.New("локальный HTTPS не подтверждён")
		}

		g.beforeBind = func() error {
			if public {
				released = true
				next, err := s.siteOperation(r, read, n, x.Version, state, "flow_release")
				if err != nil {
					return err
				}
				if next.Mode != "local" {
					return errors.New("Nginx не освободил TCP/443")
				}
				state = next
			}
			if e := s.waitFree443(r, read, n); e != nil {
				return e
			}
			return confirm()
		}
	}

	saved, err := rw.saveBoundProfile(ctx, g, name, config)
	if err == nil {
		wait, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		err = waitForListener(wait, "TCP", port, func() (portInspectState, bool) {
			st, ok := s.inspectNodePorts(r.WithContext(wait), read, n.ID, []int{port})[port]
			return st, ok
		}, func() error { return rw.reloadBoundListener(wait, *g, tag) })
		if err == nil && x.movesSite(in) {
			err = s.confirmSite(wait, n, x.Digest)
		}
		if err == nil {
			// Never undo a verified listener just because a firewall task failed.
			// The starter has already passed wizard, profile and reference checks.
			var report struct {
				Removed []string `json:"removed"`
			}
			req := r.WithContext(agenttasks.WithFlowSite(ctx))
			if e := s.nodeTask(req, read, cascadeGrant{Node: n.ID, Name: n.Name}, "ufw.management.apply", map[string]any{"cleanup_starter": true, "deadline": time.Now().Add(60 * time.Second).Unix()}, &report); e != nil {
				log.Printf("Flow starter cleanup deferred node=%s: %v", n.ID, e)
			}
			return saved, nil
		}
	}
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 75*time.Second)
	defer cancel()
	if g.live.UUID != "" {
		err = errors.Join(err, rw.restoreBoundProfile(recovery, old, *g))
	}
	if !released {
		return zero, err
	}
	// A lost PATCH response is ambiguous. Never start nginx on top of a
	// changed binding or an unverified port.
	req := r.WithContext(recovery)
	current, e := rw.getNode(recovery, old.node.UUID)
	if e != nil || !sameBinding(current, old.node) {
		return zero, errors.Join(err, errors.New("назначение изменилось, восстановление сайта остановлено"))
	}
	actual, e := s.siteOperation(req, read, n, x.Version, flowSiteState{}, "flow_check")
	if e != nil {
		return zero, errors.Join(err, e)
	}
	if actual.Mode == "staged" {
		return zero, err
	}
	if actual.Mode != "local" || state.Mode == "local" && state != actual {
		return zero, errors.Join(err, errors.New("конфигурация сайта изменилась"))
	}
	if e = s.waitFree443(req, read, n); e != nil {
		return zero, errors.Join(err, e)
	}
	restored, e := s.siteOperation(req, read, n, x.Version, actual, "flow_restore")
	if e == nil && restored.Mode != "staged" && restored.Mode != "public" {
		e = errors.New("Nginx не подтвердил возврат сайта на TCP/443")
	}
	return zero, errors.Join(err, e)
}

// Listener ownership alone says nothing about GET /. Confirm the same
// published index before cleaning up the starter, using the existing guarded
// profile and Nginx rollback path on failure.
func (s *LocalReality) confirmSite(ctx context.Context, n nodeMeta, digest string) error {
	probe := s.checkSite
	if probe == nil {
		probe = sitehealth.CheckOnce
	}
	target := sitehealth.Target{Host: strings.ToLower(n.Domain), IP: n.IP, Digest: digest}
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
		}
		if err = probe(ctx, target); err == nil {
			return nil
		}
	}
	return fmt.Errorf("HTTPS-сайт %s не прошёл проверку после переключения TCP/443 · %w", n.Domain, err)
}
