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
	"strings"
	"time"

	"github.com/looksmm/axottle/internal/auth"
)

// An operator must see the exact replacement in the persisted plan first.
// Keep only identifiers and fingerprints. Primary may contain private settings.
type firstEntry struct {
	Node    string        `json:"node"`
	Profile string        `json:"profile"`
	Inbound string        `json:"inbound"`
	Version string        `json:"site_version"`
	Hash    string        `json:"profile_revision"`
	Site    flowSiteState `json:"site"`
}

const localSiteTarget = "127.0.0.1:8443"

func wizardEntry(ctx context.Context, db *sql.DB, project string, n nodeMeta) (x firstEntry, conn string, e error) {
	e = db.QueryRowContext(ctx, `SELECT n.remnawave_node_id,n.connection_id,n.config_profile_uuid,r.params#>>'{active_inbounds,0}',
 coalesce((SELECT d.metadata_json->>'active_version' FROM decoy_site_deployments d WHERE d.node_id=n.id AND d.enabled AND lower(d.domain)=lower(n.domain)
 AND d.deploy_status IN ('installed','deployed','verified','verification_limited')),'')
 FROM nodes n JOIN agents a ON a.node_id=n.id
 JOIN node_install_recipes r ON r.node_id=n.id JOIN agent_enrollment_tokens t ON t.id=r.id AND t.node_id=n.id
 WHERE n.id=$1 AND n.project_id=$2 AND n.status='active' AND n.management_mode='axottle_managed'
 AND n.remnawave_node_id=$3 AND n.domain=$4 AND n.ip=$5
 AND r.status='success' AND r.mode='native_ssh' AND t.used_by_agent=a.id AND t.project_id=n.project_id
 AND r.params->>'remnawave_attach_mode'='create_new' AND r.params->>'deferred_registration'='false'
 AND r.params->>'ip'=n.ip AND r.params->>'node_port'=n.node_port::text AND r.params->>'connection_id'=n.connection_id
 AND r.params->>'config_profile_uuid'=n.config_profile_uuid AND jsonb_array_length(r.params->'active_inbounds')=1
 AND NOT EXISTS(SELECT 1 FROM flow_generated_resources f WHERE f.resource_type='remnawave_config_profile' AND f.metadata_json->>'node_id'=n.id)
 AND NOT EXISTS(SELECT 1 FROM node_install_recipes j WHERE j.node_id=n.id AND j.status='running')`, n.ID, project, n.RemnawaveNodeID, n.Domain, n.IP).Scan(&x.Node, &conn, &x.Profile, &x.Inbound, &x.Version)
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

func (s *LocalReality) planFirstEntries(r *http.Request, read Reader, project string, nodes map[string]nodeMeta, doc map[string]any, p *compiledPlanDoc) {
	ctx := r.Context()
	for i := range p.Profiles {
		pr := &p.Profiles[i]
		if pr.Role != "entry" {
			continue
		}
		for _, id := range pr.NodeIDs {
			n := nodes[id]
			in, block, e := pickEntryInbound(pr, id)
			if e != nil || !ownSiteEntry(in, n) {
				continue
			}
			x, conn, e := wizardEntry(ctx, s.Database, project, n)
			if e != nil {
				continue
			}
			issue := func(code, sev, msg string) {
				issues, _ := doc["issues"].([]map[string]any)
				doc["issues"] = append(issues, map[string]any{"code": code, "field": "reality.dest", "severity": sev, "message": n.Name + " · " + msg, "block_id": block, "params": map[string]any{"block_ids": []string{block}, "node_id": id}})
				if sev == "error" {
					doc["status"] = "failed"
				}
			}
			fail := func(text string) { issue("flow.first_entry_conflict", "error", text) }
			if r.Method != http.MethodPost {
				fail("Для первого входа пересоберите план и проверьте назначение ноды.")
				continue
			}
			if !firstEntryAllowed(r, read) {
				fail("Нужны права редактирования и управления нодами и SelfSteal.")
				continue
			}
			cid, url, token, err := s.loadRemnawaveConnection(ctx, s.Database, project)
			if err != nil || cid != conn {
				fail("Проверьте подключение Remnawave.")
				continue
			}
			rw := &remnawaveClient{base: strings.TrimRight(url, "/"), token: token, http: &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
			remote, err := rw.getNode(ctx, n.RemnawaveNodeID)
			if err != nil || remote.UUID != x.Node || remote.ConfigProfile.ActiveInbounds == nil {
				fail("Не удалось подтвердить назначение ноды.")
				continue
			}
			if len(remote.ConfigProfile.ActiveInbounds) == 0 {
				continue
			}
			x.Hash, e = x.verify(ctx, rw, remote, n)
			if e != nil {
				fail(e.Error())
				continue
			}
			if x.Version == "" {
				fail("Установите SelfSteal с действующим сертификатом перед первым входом REALITY.")
				continue
			}
			state, err := s.siteOperation(r, read, n, x.Version, flowSiteState{}, "flow_check")
			if err != nil {
				fail(err.Error())
				continue
			}
			x.Site = state
			if p.FirstEntries == nil {
				p.FirstEntries = map[string]firstEntry{}
			}
			p.FirstEntries[id] = x
			doc["first_entries"] = p.FirstEntries
			issue("flow.first_entry", "warning", "При применении Flow снимет с этой ноды тестовый Shadowsocks на 1234 и назначит VLESS на TCP/443. Профиль Primary сохранится. Агент снимет общие разрешения UFW для свободного 1234. Для SelfSteal останутся HTTP на 80 и локальный HTTPS на 127.0.0.1:8443.")
		}
	}
}
