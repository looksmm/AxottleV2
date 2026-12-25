package flowtools

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// ManagedSite accepts only a node and a reviewed file identity. The browser
// cannot supply Nginx text, a filename, an address or an arbitrary task.
func (s *LocalReality) ManagedSite(w http.ResponseWriter, r *http.Request, read Reader) {
	w.Header().Set("Cache-Control", "no-store")
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/flow-tools/managed-sites/")
	project := r.Header.Get("X-Axottle-Project")
	if !identifier.MatchString(id) || !identifier.MatchString(project) {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	if !sameSite(r) || !firstEntryAllowed(r, read) {
		w.WriteHeader(403)
		return
	}
	var q struct{ Action, Revision, Version string }
	if !readOnlyJSON(r, w, &q) || r.URL.RawQuery != "" ||
		(q.Action != "flow_check" && q.Action != "normalize_public") ||
		(q.Action == "normalize_public" && (len(q.Revision) != 64 || q.Version == "")) {
		w.WriteHeader(400)
		return
	}
	var scope node
	if read(r, "/api/v1/nodes/"+id, &scope) != 200 || scope.ID != id {
		w.WriteHeader(404)
		return
	}
	if s.Database == nil || s.PostTask == nil {
		w.WriteHeader(503)
		return
	}
	nodes, err := loadProjectNodes(r.Context(), s.Database, project)
	n := nodes[id]
	if err != nil || n.siteVersion == "" || n.CDN.Address != "" {
		response(w, 409, map[string]string{"error": "Не найден действующий сайт SelfSteal для этой ноды."})
		return
	}
	st, err := s.siteOperation(r, read, n, n.siteVersion, flowSiteState{}, "flow_check")
	if err == nil && q.Action == "normalize_public" {
		if !st.LegacyPublic || q.Revision != st.Revision || q.Version != n.siteVersion {
			err = errors.New("проверьте режим сайта, версию и ревизию файла")
		} else {
			st, err = s.normalizePublicSite(r, read, project, n, st)
		}
	}
	if err != nil {
		response(w, 409, map[string]string{"error": err.Error()})
		return
	}
	response(w, 200, struct {
		flowSiteState
		Version string `json:"version"`
	}{st, n.siteVersion})
}

var errSiteInventory = errors.New("не удалось подтвердить привязку сайта и полный список зависимостей")
var errSitePort = errors.New("порт 8443 используется в Flow, Relay или Remnawave")

func (s *LocalReality) normalizePublicSite(r *http.Request, read Reader, project string, n nodeMeta, before flowSiteState) (flowSiteState, error) {
	// Serialize with Apply. Once dispatched, keep the lock while waiting for
	// this exact task, even if the caller disconnects during a graceful reload.
	ctx := r.Context()
	run, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	tx, err := s.Database.BeginTx(run, nil)
	if err != nil {
		return before, errSiteInventory
	}
	defer tx.Rollback()
	var held bool
	if tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1, 84))`, project).Scan(&held) != nil || !held {
		return before, errors.New("дождитесь завершения операции Flow")
	}
	cid, base, token, err := s.loadRemnawaveConnection(ctx, s.Database, project)
	if err != nil || cid == "" || base == "" || token == "" {
		return before, errSiteInventory
	}
	addrs, err := siteDependencies(ctx, tx, project, cid, n)
	if err != nil {
		return before, err
	}
	rw := remnawaveClient{base: base, token: token, http: &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if err = rw.checkSitePortUnused(ctx, n, addrs); err != nil {
		return before, err
	}
	end, _ := run.Deadline()
	if ctx.Err() != nil || time.Until(end) < 76*time.Second {
		return before, errSiteInventory
	}
	after, err := s.siteOperation(r.WithContext(run), read, n, n.siteVersion, before, "normalize_public")
	if err == nil && (after.Mode != "public" || after.Revision == before.Revision) {
		err = errors.New("агент не подтвердил новую публичную конфигурацию")
	}
	return after, err
}

func siteDependencies(ctx context.Context, tx *sql.Tx, project, cid string, n nodeMeta) (siteAddresses, error) {
	var ready, relay bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT FROM nodes n JOIN decoy_site_deployments d ON d.node_id=n.id
 WHERE n.id=$1 AND n.project_id=$2 AND n.status='active' AND n.connection_id=$3
 AND n.management_mode IN ('managed','axottle_managed') AND n.remnawave_node_id=$4 AND n.ip=$5
 AND d.enabled AND lower(d.domain)=lower($6) AND d.web_server='nginx' AND d.metadata_json->>'active_version'=$7
 AND NOT EXISTS (SELECT FROM core_flow_apply_operations WHERE project_id=$2 AND status IN ('reconciliation_required','removing'))),
 EXISTS(SELECT FROM core_tcp_relays WHERE target_id=$1 AND target_port=8443 AND state<>'disabled')`,
		n.ID, project, cid, n.RemnawaveNodeID, n.IP, n.Domain, n.siteVersion).Scan(&ready, &relay); err != nil || !ready {
		return nil, errSiteInventory
	}
	if relay {
		return nil, errSitePort
	}
	a := siteAddresses{}
	rows, err := tx.QueryContext(ctx, `SELECT ip FROM node_ips WHERE node_id=$1 AND present
 UNION SELECT domain FROM node_domains WHERE node_id=$1`, n.ID)
	if err != nil {
		return nil, errSiteInventory
	}
	defer rows.Close()
	a.add(n.IP)
	a.add(n.Domain)
	for rows.Next() {
		var address string
		if rows.Scan(&address) != nil {
			return nil, errSiteInventory
		}
		a.add(address)
	}
	if rows.Err() != nil {
		return nil, errSiteInventory
	}
	rows, err = tx.QueryContext(ctx, `SELECT c.node_id,c.body_fragment_json FROM node_config_contributions c
 JOIN connection_bundles b ON b.id=c.bundle_id WHERE b.project_id=$1 AND c.status='active'
 UNION ALL SELECT coalesce(h.metadata_json->>'node_id',''),h.metadata_json FROM flow_generated_resources h
 JOIN connection_bundles b ON b.id=h.bundle_id AND b.active_version_id=h.version_id
 WHERE b.project_id=$1 AND h.resource_type='remnawave_host'`, project)
	if err != nil {
		return nil, errSiteInventory
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var raw []byte
		var obj map[string]any
		if rows.Scan(&id, &raw) != nil || json.Unmarshal(raw, &obj) != nil || obj == nil {
			return nil, errSiteInventory
		}
		if a.uses8443(obj, id == n.ID) {
			return nil, errSitePort
		}
	}
	if rows.Err() != nil {
		return nil, errSiteInventory
	}
	return a, nil
}

func (c *remnawaveClient) checkSitePortUnused(ctx context.Context, n nodeMeta, a siteAddresses) error {
	node, err := c.boundNode(ctx, n)
	if err != nil || node.ConfigProfile.ActiveConfigProfileUUID == "" {
		return errSiteInventory
	}
	active := node.ConfigProfile.ActiveConfigProfileUUID
	// Remnawave retains old profiles after a reassignment. A disconnected
	// node can come back with its current profile, so exclude only explicitly
	// disabled nodes. Missing assignments must not authorize a reload.
	var nodes []struct {
		remnaNode
		Disabled bool `json:"isDisabled"`
	}
	if c.call(ctx, http.MethodGet, "/nodes", nil, &nodes) != nil {
		return errSiteInventory
	}
	assigned, members := map[string]bool{}, map[string]bool{}
	for _, peer := range nodes {
		id := peer.ConfigProfile.ActiveConfigProfileUUID
		if peer.UUID == "" || members[peer.UUID] || peer.UUID == node.UUID && (peer.Disabled || id != active) {
			return errSiteInventory
		}
		members[peer.UUID] = true
		if !peer.Disabled {
			if id == "" {
				return errSiteInventory
			}
			assigned[id] = true
		}
	}
	if !members[node.UUID] {
		return errSiteInventory
	}
	var catalog struct {
		Profiles []remnaConfigProfile `json:"configProfiles"`
		Total    *int                 `json:"total"`
	}
	if c.call(ctx, http.MethodGet, "/config-profiles", nil, &catalog) != nil || catalog.Total != nil && *catalog.Total != len(catalog.Profiles) {
		return errSiteInventory
	}
	seen := map[string]bool{}
	for _, p := range catalog.Profiles {
		if p.UUID == "" || seen[p.UUID] {
			return errSiteInventory
		}
		seen[p.UUID] = true
		if !assigned[p.UUID] {
			continue
		}
		if p.Config == nil {
			return errSiteInventory
		}
		if a.uses8443(p.Config, p.UUID == active) {
			return errSitePort
		}
		delete(assigned, p.UUID)
	}
	if len(assigned) != 0 {
		return errSiteInventory
	}
	hosts, err := c.listHosts(ctx)
	if err != nil || hosts == nil {
		return errSiteInventory
	}
	for _, h := range hosts {
		if h.UUID == "" || h.Address == "" || h.Port < 1 {
			return errSiteInventory
		}
		if h.Port == 8443 && (h.Inbound.ProfileUUID == active || a.matches(h.Address, false) || a.matches(h.SNI, false) || a.matches(h.Host, false)) ||
			a.uses8443(h.Extra, h.Inbound.ProfileUUID == active) {
			return errSitePort
		}
	}
	return nil
}

// Loopback belongs to this node only inside its own profile/contribution.
// Public addresses and names must be checked across the entire project.
type siteAddresses map[string]bool

func siteAddress(raw string) string {
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if ip, err := netip.ParseAddr(strings.Trim(name, "[]")); err == nil {
		return ip.Unmap().String()
	}
	return name
}

func (a siteAddresses) add(raw string) {
	if name := siteAddress(raw); name != "" {
		a[name] = true
	}
}

func (a siteAddresses) matches(raw string, local bool) bool {
	name := siteAddress(raw)
	ip, _ := netip.ParseAddr(name)
	return a[name] || local && (name == "localhost" || ip.IsLoopback() || ip.IsUnspecified())
}

func (a siteAddresses) uses8443(v any, local bool) bool {
	switch t := v.(type) {
	case []any:
		for _, sub := range t {
			if a.uses8443(sub, local) {
				return true
			}
		}
	case map[string]any:
		if intVal(t["port"]) == 8443 || stringVal(t["port"]) == "8443" {
			if local {
				return true
			}
			for _, key := range []string{"address", "host", "server", "serverName", "sni", "target", "dest", "listen", "ip"} {
				if a.matches(stringVal(t[key]), false) {
					return true
				}
			}
		}
		for _, sub := range t {
			if a.uses8443(sub, local) {
				return true
			}
		}
	case string:
		if !strings.Contains(t, ":8443") {
			return false
		}
		addr := strings.TrimSpace(t)
		if u, err := url.Parse(addr); err == nil && u.Host != "" {
			addr = u.Host
		}
		host, port, err := net.SplitHostPort(addr)
		return err == nil && port == "8443" && a.matches(host, local)
	}
	return false
}
