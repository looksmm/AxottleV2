package flowtools

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/auth"
	"github.com/looksmm/AxottleV2-engine/runtime/availabilitystore"
)

// An operator must see the exact replacement in the persisted plan first.
// Keep only identifiers and fingerprints. Primary may contain private settings.
type firstEntry struct {
	Direct  firstListener `json:"direct_entry,omitzero"`
	CDN     bool          `json:"yandex_cdn,omitempty"`
	Transit bool          `json:"transit,omitempty"`
	Node    string        `json:"node"`
	Profile string        `json:"profile"`
	Inbound string        `json:"inbound"`
	Version string        `json:"site_version"`
	Digest  string        `json:"site_digest,omitempty"`
	Hash    string        `json:"profile_revision"`
	Site    flowSiteState `json:"site"`
}

type firstListener struct {
	Protocol string `json:"protocol"`
	Network  string `json:"network"`
	Security string `json:"security"`
	Port     int    `json:"port"`
}

func (l firstListener) present() bool { return l != (firstListener{}) }

func firstListenerLabel(in map[string]any) string {
	if isHysteria(in) {
		return fmt.Sprintf("Hysteria2 · UDP/%d", intVal(in["port"]))
	}
	return fmt.Sprintf("%s · TCP/%d", transportLabel(in), intVal(in["port"]))
}

const localSiteTarget = "127.0.0.1:8443"

func wizardEntry(ctx context.Context, db *sql.DB, project string, n nodeMeta) (x firstEntry, conn string, e error) {
	e = db.QueryRowContext(ctx, `SELECT n.remnawave_node_id,n.connection_id,n.config_profile_uuid,r.params#>>'{active_inbounds,0}',
 coalesce(d.metadata_json->>'active_version',''),coalesce(d.metadata_json->>'native_index_sha256','')
 FROM nodes n JOIN agents a ON a.node_id=n.id
 LEFT JOIN LATERAL (SELECT metadata_json FROM decoy_site_deployments WHERE node_id=n.id AND enabled AND lower(domain)=lower(n.domain)
 AND deploy_status IN ('installed','deployed','verified','verification_limited') ORDER BY updated_at DESC,id LIMIT 1) d ON true
 JOIN node_install_recipes r ON r.node_id=n.id
 JOIN node_install_recipes orig ON orig.node_id=n.id AND orig.mode='native_ssh' AND orig.status='success'
 JOIN agent_enrollment_tokens t ON t.id=orig.id AND t.node_id=n.id
 WHERE n.id=$1 AND n.project_id=$2 AND n.status='active' AND n.management_mode='axottle_managed'
 AND n.remnawave_node_id=$3 AND n.domain=$4 AND n.ip=$5
 AND r.status='success' AND t.used_by_agent=a.id AND t.project_id=n.project_id
 AND (r.id=orig.id OR (r.mode='register_standby' AND r.params->>'registration_agent_id'=a.id
 AND orig.params->>'remnawave_attach_mode'='create_new' AND orig.params->>'deferred_registration'='true'
 AND orig.params->>'ip'=n.ip AND orig.params->>'node_port'=n.node_port::text AND orig.params->>'connection_id'=n.connection_id
 AND orig.finished_at<=r.created_at))
 AND r.params->>'remnawave_attach_mode'='create_new' AND r.params->>'deferred_registration'='false'
 AND r.params->>'ip'=n.ip AND r.params->>'node_port'=n.node_port::text AND r.params->>'connection_id'=n.connection_id
 AND r.params->>'config_profile_uuid'=n.config_profile_uuid AND jsonb_array_length(r.params->'active_inbounds')=1
 AND NOT EXISTS(SELECT 1 FROM flow_generated_resources f WHERE f.resource_type='remnawave_config_profile' AND f.metadata_json->>'node_id'=n.id)
 AND NOT EXISTS(SELECT 1 FROM node_install_recipes j WHERE j.node_id=n.id AND j.status='running')`, n.ID, project, n.RemnawaveNodeID, n.Domain, n.IP).Scan(&x.Node, &conn, &x.Profile, &x.Inbound, &x.Version, &x.Digest)
	return
}

var placeholderTag = regexp.MustCompile(`^Shadowsocks_[0-9]+$`)

func (x firstEntry) matches(n remnaNode) bool {
	a := n.ConfigProfile
	return x.Node != "" && n.UUID == x.Node && x.Profile != "" && a.ActiveConfigProfileUUID == x.Profile && len(a.ActiveInbounds) == 1 && x.Inbound != "" && a.ActiveInbounds[0].UUID == x.Inbound && placeholderTag.MatchString(a.ActiveInbounds[0].Tag)
}
func (x firstEntry) starterHash(n remnaNode, p remnaConfigProfile) string {
	if !x.matches(n) || p.UUID != x.Profile || p.Name != "Primary config" || len(p.Inbounds) != 1 || p.Inbounds[0] != n.ConfigProfile.ActiveInbounds[0] {
		return ""
	}
	ins := sliceAny(p.Config["inbounds"])
	if len(ins) != 1 {
		return ""
	}
	in := cloneMap(ins[0])
	settings, _ := in["settings"].(map[string]any)
	clients, ok := settings["clients"].([]any)
	if !ok || len(clients) != 0 || in["tag"] != p.Inbounds[0].Tag || in["protocol"] != "shadowsocks" || intVal(in["port"]) != 1234 || settings["password"] != nil {
		return ""
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (x firstEntry) verify(ctx context.Context, rw *remnawaveClient, n remnaNode, meta nodeMeta) (string, error) {
	conflict := errors.New("стартовый вход изменён, занят или не подтверждён. Сверьте профиль, хосты и сквады Remnawave")
	if !x.matches(n) {
		return "", conflict
	}
	p, e := rw.getConfigProfile(ctx, x.Profile)
	h := x.starterHash(n, p)
	if e != nil || h == "" || x.Hash != "" && x.Hash != h {
		return "", conflict
	}
	hosts, e := rw.listHosts(ctx)
	if e != nil || hosts == nil {
		return "", conflict
	}
	for _, host := range hosts {
		if host.Inbound.InboundUUID == x.Inbound || host.Inbound.ProfileUUID == x.Profile || host.Port == 1234 && (host.Address == meta.IP || strings.EqualFold(host.Address, meta.Domain)) {
			return "", conflict
		}
	}
	var squads struct {
		InternalSquads []struct {
			UUID     string
			Inbounds []remnaInboundRef
		}
	}
	if rw.call(ctx, http.MethodGet, "/internal-squads", nil, &squads) != nil || squads.InternalSquads == nil {
		return "", conflict
	}
	for _, s := range squads.InternalSquads {
		if s.UUID == "" || s.Inbounds == nil {
			return "", conflict
		}
		for _, in := range s.Inbounds {
			if in.UUID == "" || in.UUID == x.Inbound {
				return "", conflict
			}
		}
	}
	return h, nil
}

func ownSiteEntry(in map[string]any, n nodeMeta) bool {
	ss, _ := in["streamSettings"].(map[string]any)
	rs, _ := ss["realitySettings"].(map[string]any)
	t := realityTargetOf(in)
	if n.Domain == "" || in["protocol"] != "vless" || ss["security"] != "reality" || intVal(in["port"]) != 443 || !(strings.EqualFold(t, n.Domain+":443") || strings.EqualFold(t, n.Domain+":8443")) {
		return false
	}
	for _, name := range sliceStrings(rs["serverNames"]) {
		if strings.EqualFold(name, n.Domain) {
			return true
		}
	}
	return false
}

// Only a single public listener linked straight to the Internet may replace
// the unused wizard starter without requiring a REALITY site. The remote
// ownership, references and revision are verified separately before every bind.
func directStarter(p *compiledPlanDoc, n nodeMeta, in map[string]any) firstListener {
	if len(p.Profiles) != 1 || len(p.Relays) != 0 || len(p.Palette.Fronts) != 0 || p.Palette.WebPools != nil || n.CDN.Address != "" || ownSiteEntry(in, n) {
		return firstListener{}
	}
	pr := p.Profiles[0]
	if pr.Role != "entry" || len(pr.NodeIDs) != 1 || pr.NodeIDs[0] != n.ID || len(pr.OutboundNodeIDs) != 0 || len(sliceAny(pr.Body["inbounds"])) != 1 {
		return firstListener{}
	}
	routing, _ := pr.Body["routing"].(map[string]any)
	rules := sliceAny(routing["rules"])
	if len(rules) != 1 {
		return firstListener{}
	}
	rule := cloneMap(rules[0])
	tags := sliceStrings(rule["inboundTag"])
	if len(tags) != 1 || tags[0] != in["tag"] || rule["outboundTag"] != "DIRECT" || rule["balancerTag"] != nil {
		return firstListener{}
	}
	return directSignature(in, n)
}

func directSignature(in map[string]any, n nodeMeta) firstListener {
	port := intVal(in["port"])
	if !validTLSPort(port) || !strings.HasPrefix(stringVal(in["tag"]), "entry-") || in["listen"] != "0.0.0.0" {
		return firstListener{}
	}
	ss, _ := wsStream(in)
	network := transportName(ss, "network")
	if isHysteria(in) {
		if network != "hysteria" || ss["security"] != "tls" {
			return firstListener{}
		}
	} else {
		if in["protocol"] != "vless" {
			return firstListener{}
		}
		switch network {
		case "raw", "xhttp", "grpc", "ws", "httpupgrade":
		default:
			return firstListener{}
		}
	}
	switch ss["security"] {
	case "tls":
		if !validEntryTLS(in, n.Domain) {
			return firstListener{}
		}
	case "reality":
		if realityTargetOf(in) == "" || ownSiteEntry(in, n) {
			return firstListener{}
		}
	default:
		return firstListener{}
	}
	return firstListener{Protocol: stringVal(in["protocol"]), Network: network, Security: stringVal(ss["security"]), Port: port}
}

func (x firstEntry) movesSite(in map[string]any) bool {
	return !x.CDN && !x.Transit && x.Version != "" && !isHysteria(in) && intVal(in["port"]) == 443
}

func (x firstEntry) accepts(plan *compiledPlanDoc, n nodeMeta, in map[string]any) bool {
	if x.Transit || x.CDN != n.acceptsCDN(in) || x.Direct != directStarter(plan, n, in) {
		return false
	}
	if x.CDN {
		return !x.Direct.present()
	}
	if !x.Direct.present() {
		return ownSiteEntry(in, n)
	}
	return !x.movesSite(in) && x.Site == (flowSiteState{})
}

func firstEntryAllowed(r *http.Request, read Reader) bool {
	var user struct {
		Admin       bool     `json:"is_admin"`
		Super       bool     `json:"is_bootstrap_superuser"`
		Permissions []string `json:"permissions"`
	}
	if read(r, "/api/v1/auth/me", &user) != 200 {
		return false
	}
	a := auth.Admin{Permissions: user.Permissions}
	return user.Admin || user.Super || a.Can(auth.PermNodesEdit) && a.Can(auth.PermNodesOperate) && a.Can(auth.PermSelfStealManage)
}

// The same merge selects the listener for the plan, the final pre-write check
// and the actual profile. Never compare a UDP listener with the TCP entry.
func checkEntryMerge(g *profileGuard, n nodeMeta, in map[string]any, port int) error {
	if isHysteria(in) || g.starter != nil {
		return nil
	}
	wanted := cloneMap(in)
	wanted["port"] = port
	fragment := map[string]any{"inbounds": []any{wanted}}
	_, tag, e := mergeSharedEntryConfig(g.live.Config, fragment, n.Domain, stringVal(wanted["tag"]), port, "")
	if e != nil {
		return fmt.Errorf("%s · %w", n.Name, e)
	}
	if id := findInboundUUID(g.live.Inbounds, tag); id != "" && !slices.Contains(inboundIDs(g.node), id) {
		return fmt.Errorf("%s · вход TCP/%d отключён в Remnawave. Включите его или выберите свободный порт.", n.Name, port)
	}
	return nil
}

func transportLabel(in map[string]any) string {
	ss, _ := in["streamSettings"].(map[string]any)
	net := transportName(ss, "network")
	switch net {
	case "", "raw":
		net = "tcp"
	case "splithttp":
		net = "xhttp"
	}
	return strings.ToUpper(firstNonEmpty(transportName(in, "protocol"), "?") + " " + net + " + " + firstNonEmpty(transportName(ss, "security"), "none"))
}

func bindingIssue(doc map[string]any, n nodeMeta, block, code, severity, msg string) {
	parent, _, _ := strings.Cut(block, "/pool/")
	field := "assigned_node_ids"
	if code == "flow.entry_port_conflict" {
		field = "transport"
	} else if code == "flow.site_https_conflict" || code == "flow.site_return" {
		field = "advanced.port"
	} else if code == "flow.cdn_origin" {
		field = "cdn_provider"
	} else if code == "flow.ws_origin" {
		field = "cloudflare_origin"
	} else if code == "flow.ws_certificate" || code == "flow.entry_certificate" {
		field = "tls"
	} else if code == "flow.relay_path" {
		field = "relay_id"
	}
	issues, _ := doc["issues"].([]map[string]any)
	doc["issues"] = append(issues, map[string]any{"code": code, "field": field, "severity": severity, "message": msg, "block_id": parent, "params": map[string]any{"block_ids": []string{block}, "node_id": n.ID, "node_name": n.Name}})
	if severity == "error" {
		doc["status"] = "failed"
	}
}

// Only explicit compilation by an operator with Apply permission reads live
// Remnawave bindings. Cached plans and read-only views cannot issue node tasks.
func (s *LocalReality) planBindings(r *http.Request, read Reader, project string, nodes map[string]nodeMeta, doc map[string]any, p *compiledPlanDoc) {
	ctx := r.Context()
	var rw *remnawaveClient
	var cid string
	entries := map[string]bool{}
	for _, pr := range p.Profiles {
		if pr.Role == "entry" {
			for _, id := range pr.NodeIDs {
				entries[id] = true
			}
		}
	}
	if r.Method == http.MethodPost {
		for _, path := range p.RelayPaths {
			if b, ok := p.Relays[path.Target]; ok {
				if err := b.CheckAddress(ctx, s.lookupRelay); err != nil {
					bindingIssue(doc, nodeMeta{ID: b.ID, Name: b.Name}, path.Block, "flow.relay_path", "error", err.Error())
				}
			}
		}
		conn, url, token, e := s.loadRemnawaveConnection(ctx, s.Database, project)
		if e != nil {
			bindingIssue(doc, nodeMeta{}, "", "flow.profile_conflict", "error", "Не удалось загрузить подключение Remnawave. Проверьте настройки проекта.")
			return
		}
		cid = conn
		rw = &remnawaveClient{base: strings.TrimRight(url, "/"), token: token, http: &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, journal: &profileJournal{s.Database, project, cid, p.BundleID, ""}}
	}
	for i := range p.Profiles {
		pr := &p.Profiles[i]
		transit := pr.Role == "transit"
		if !transit && pr.Role != "entry" {
			continue
		}
		for _, id := range pr.NodeIDs {
			if transit && entries[id] {
				continue
			}
			n := nodes[id]
			in, block, e := pickEntryInbound(pr, id)
			if e != nil {
				bindingIssue(doc, n, block, "flow.profile_conflict", "error", n.Name+" · не найден вход в плане.")
				continue
			}
			issue := func(code, sev, msg string) { bindingIssue(doc, n, block, code, sev, msg) }
			if sites, _ := doc["site_checks"].(map[string]bool); !transit && sites[id] && takesSiteHTTPS(in, intVal(in["port"])) {
				// entrySiteChecks already rejected this listener.
				continue
			}
			cdn := !transit && n.acceptsCDN(in)
			if cdn {
				if p.Palette.Yandex[id] != n.CDN {
					issue("flow.cdn_origin", "error", "Требуется новый план с актуальным доменом CDN.")
					continue
				}
				if r.Method == http.MethodPost {
					if err := checkYandex(ctx, n); err != nil {
						issue("flow.cdn_origin", "error", n.Name+" · "+err.Error())
						continue
					}
					worker := availabilitystore.Worker{DB: s.Database, Wake: s.WakeAvailability}
					checkCDNTransit(ctx, project, block, n, pr, doc, worker.CheckTransit)
				}
			}
			if !transit {
				if err := checkWebCertificate(ctx, s.Database, n, in); err != nil {
					code := "flow.entry_certificate"
					if _, ws := wsStream(in); ws {
						code = "flow.ws_certificate"
					}
					issue(code, "error", n.Name+" · "+err.Error())
					continue
				}
			}
			direct := directStarter(p, n, in)
			eligible := transit || cdn || ownSiteEntry(in, n) || direct.present()
			x, conn, wizardErr := wizardEntry(ctx, s.Database, project, n)
			if rw == nil {
				if wizardErr == nil && eligible {
					issue("flow.first_entry_conflict", "error", n.Name+" · пересоберите план для проверки стартового профиля.")
				}
				continue
			}
			if n.RemnawaveNodeID == "" {
				var standby bool
				err := s.Database.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM nodes n WHERE n.id=$1 AND n.project_id=$2
 AND n.status='active' AND n.management_mode='axottle_managed' AND n.traffic_status='standby' AND n.remnawave_node_id IS NULL
 AND EXISTS (SELECT 1 FROM node_install_recipes r WHERE r.node_id=n.id AND r.mode='native_ssh' AND r.status='success'
 AND r.params->>'deferred_registration'='true'))`, n.ID, project).Scan(&standby)
				if err == nil && standby {
					issue("flow.profile_conflict", "error", n.Name+" в резерве. В разделе «Ноды» откройте «Добавить ноду», выберите её из резерва и зарегистрируйте с Primary config. Затем пересоберите план.")
					continue
				}
			}
			remote, e := rw.boundNode(ctx, n)
			if e != nil {
				issue("flow.profile_conflict", "error", e.Error())
				continue
			}
			if wizardErr == nil && x.matches(remote) && eligible {
				if !firstEntryAllowed(r, read) || cid != conn {
					issue("flow.first_entry_conflict", "error", n.Name+" · проверьте подключение и права управления нодой и SelfSteal.")
					continue
				}
				x.Hash, e = x.verify(ctx, rw, remote, n)
				if e != nil {
					issue("flow.first_entry_conflict", "error", n.Name+" · "+e.Error())
					continue
				}
				x.Transit = transit
				x.Direct = direct
				msg := "Flow отключит тестовый Shadowsocks на 1234 на этой ноде и назначит профиль выхода. Профиль Primary и сайт сохранятся."
				if cdn {
					x.CDN = true
					msg = "Flow заменит тестовый вход Primary локальным XHTTP на 127.0.0.1:9003. HTTPS останется в Nginx."
				} else if direct.present() && x.movesSite(in) {
					issue("flow.site_https_conflict", "error", siteConflict(n, in))
					continue
				} else if direct.present() {
					msg = "Flow заменит тестовый вход на 1234 только на этой ноде. Прямой вход " + firstListenerLabel(in) + ". Профиль Primary сохранится."
				} else if !transit {
					if x.Version == "" {
						issue("flow.first_entry_conflict", "error", n.Name+" · установите SelfSteal с действующим сертификатом перед первым входом REALITY.")
						continue
					}
					x.Site, e = s.siteOperation(r, read, n, x.Version, flowSiteState{}, "flow_check")
					if e != nil {
						issue("flow.first_entry_conflict", "error", n.Name+" · "+e.Error())
						continue
					}
					if x.Site.LegacyPublic {
						issue("flow.first_entry_conflict", "error", n.Name+" · сначала приведите старый публичный сайт к штатной конфигурации и пересоберите план.")
						continue
					}
					msg = "Flow заменит тестовый Shadowsocks на 1234 входом " + firstListenerLabel(in) + ". Профиль Primary сохранится. Для SelfSteal останутся HTTP на 80 и локальный HTTPS на 127.0.0.1:8443."
				}
				if p.FirstEntries == nil {
					p.FirstEntries = map[string]firstEntry{}
				}
				p.FirstEntries[id] = x
				doc["first_entries"] = p.FirstEntries
				issue("flow.first_entry", "warning", n.Name+" · "+msg)
				continue
			}
			guard, e := rw.guardBinding(ctx, s.Database, project, cid, n, remote, pr.Role)
			if e != nil {
				issue("flow.profile_conflict", "error", e.Error())
				continue
			}
			if !transit {
				move, err := s.reviewSiteReturn(r, read, p, guard, in)
				if err != nil {
					issue("flow.site_https_conflict", "error", err.Error())
					continue
				}
				guard.restoreSite = move
				if e := rw.checkEntryMerge(ctx, guard, n, in, intVal(in["port"]), block); e != nil {
					issue("flow.entry_port_conflict", "error", e.Error())
				} else if move != nil {
					doc["site_return"] = move
					issue("flow.site_return", "warning", fmt.Sprintf("%s · XHTTP перейдёт с TCP/443 на TCP/%d. Nginx снова примет HTTPS для %s. Обновите подписки в клиентах.", n.Name, move.Port, n.Domain))
				}
			}
		}
	}
	if rw != nil && doc["status"] == "compiled" {
		s.previewLocalSites(r, read, nodes, doc, p)
	}
}

func (s *LocalReality) previewLocalSites(r *http.Request, read Reader, nodes map[string]nodeMeta, doc map[string]any, p *compiledPlanDoc) {
	guards := make(map[string]*profileGuard, len(p.FirstEntries))
	for id, x := range p.FirstEntries {
		guards[id] = &profileGuard{starter: &x}
	}
	var profiles []*compiledProfile
	for i := range p.Profiles {
		if role := p.Profiles[i].Role; role == "entry" || role == "transit" {
			profiles = append(profiles, &p.Profiles[i])
		}
	}
	// Preview records every failed check on its own block.
	s.visitLocalSites(r, read, nodes, guards, doc, profiles...)
}
