package flowtools

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/flowstore"
)

// Journal only public resource identifiers and hashes. Never persist remote
// profiles, access tokens, VLESS credentials or subscription links here.
type removalItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Hash string `json:"-"`
}
type removalManifest struct {
	Project, Flow, Connection, Active string
	Hosts, Templates, Profiles        map[string]string
	UserID                            int64
	Squad                             string
	Inbounds                          []string
}
type removalPlan struct {
	Name      string        `json:"name"`
	HANodes   []string      `json:"ha_nodes,omitempty"`
	Applied   bool          `json:"applied"`
	Resuming  bool          `json:"resuming"`
	Revision  string        `json:"revision"`
	Hosts     []removalItem `json:"hosts"`
	Templates []removalItem `json:"templates"`
	Profiles  []removalItem `json:"profiles"`
	Account   string        `json:"account,omitempty"`
	Preserved []string      `json:"preserved"`
	manifest  removalManifest
	client    *remnawaveClient
	system    *systemAccess
	edits     map[string]map[string]any
}

var errUnsafeRemoval = errors.New("resource ownership changed")
var errRemovalRemote = errors.New("remnawave unavailable")

func removalHash(v any) string {
	raw, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func removalError(w http.ResponseWriter, status int, code string) {
	response(w, status, map[string]string{"code": "flow." + code, "error": code})
}

// RemoveFlow is reached only after the native API has checked delete and
// project permissions. An applied Flow additionally requires apply rights.
func (s *LocalReality) RemoveFlow(w http.ResponseWriter, r *http.Request, project, flow, actor string, canApply bool) {
	write := r.Method == http.MethodDelete
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Minute)
	defer cancel()
	tx, e := s.Database.BeginTx(ctx, nil)
	if e != nil {
		removalError(w, 500, "storage")
		return
	}
	defer tx.Rollback()
	var held bool
	if e = tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,84))`, project).Scan(&held); e != nil || !held {
		removalError(w, 409, "busy")
		return
	}
	var p removalPlan
	var active, owner, stamp string
	var pending, live bool
	e = tx.QueryRowContext(ctx, `SELECT b.name,coalesce(b.active_version_id,''),b.ownership,
 md5(to_jsonb(b)::text||coalesce((SELECT md5(v.graph_snapshot_json::text) FROM connection_bundle_versions v WHERE v.id=b.draft_version_id),'')),
 EXISTS(SELECT FROM core_flow_apply_operations WHERE project_id=b.project_id AND
 (status='reconciliation_required' OR (status='removing' AND flow_id<>b.id))),
 EXISTS(SELECT FROM flow_generated_resources WHERE bundle_id=b.id UNION ALL
 SELECT FROM node_config_contributions WHERE bundle_id=b.id UNION ALL
 SELECT FROM core_flow_apply_operations WHERE flow_id=b.id AND status='applied' UNION ALL
 SELECT FROM service_identities WHERE connection_unit_id=b.id UNION ALL
 SELECT FROM connection_bundle_versions WHERE bundle_id=b.id AND applied_at IS NOT NULL)
 FROM connection_bundles b WHERE id=$1 AND project_id=$2 FOR UPDATE OF b`, flow, project).Scan(&p.Name, &active, &owner, &stamp, &pending, &live)
	if errors.Is(e, sql.ErrNoRows) {
		removalError(w, 404, "missing")
		return
	}
	if e != nil {
		removalError(w, 500, "storage")
		return
	}
	p.Applied = active != ""
	if p.Applied && !canApply {
		removalError(w, 403, "apply_required")
		return
	}
	if owner != "managed_by_flow_builder" || live && !p.Applied {
		removalError(w, 409, "unsafe")
		return
	}
	if pending && p.Applied {
		removalError(w, 409, "busy")
		return
	}
	p.manifest = removalManifest{Project: project, Flow: flow, Active: active, Hosts: map[string]string{}, Templates: map[string]string{}, Profiles: map[string]string{}}
	if p.Applied {
		p.HANodes, e = activeHANodes(ctx, tx, project, flow)
		if e != nil {
			removalError(w, 500, "storage")
			return
		}
		var saved []byte
		e = tx.QueryRowContext(ctx, `SELECT source_graph FROM core_flow_apply_operations WHERE project_id=$1 AND flow_id=$2 AND status='removing'`, project, flow).Scan(&saved)
		if e == nil {
			if json.Unmarshal(saved, &p.manifest) != nil || p.manifest.Flow != flow || p.manifest.Project != project || p.manifest.Active != active {
				removalError(w, 409, "unsafe")
				return
			}
			p.Resuming = true
		} else if !errors.Is(e, sql.ErrNoRows) {
			removalError(w, 500, "storage")
			return
		}
		if e = s.inspectRemoval(r.Context(), tx, &p); e != nil {
			switch {
			case errors.Is(e, errUnsafeRemoval):
				removalError(w, 409, "unsafe")
			case errors.Is(e, errRemovalRemote):
				removalError(w, 502, "remote")
			default:
				removalError(w, 500, "storage")
			}
			return
		}
	}
	p.Revision = removalHash([]any{stamp, p.manifest, p})
	if !write {
		response(w, 200, p)
		return
	}
	if r.URL.Query().Get("revision") != p.Revision {
		removalError(w, 409, "changed")
		return
	}
	if r.Context().Err() != nil {
		return
	}
	// The project lock remains held through the remote steps. The durable
	// receipt lives outside this transaction so a lost response is resumable.
	if p.Applied && !p.Resuming {
		data, _ := json.Marshal(p.manifest)
		_, e = s.Database.ExecContext(ctx, `INSERT INTO core_flow_apply_operations(project_id,flow_id,plan_id,revision,draft_id,status,source_graph)
  VALUES($1,$2,'remove',$3,'','removing',$4::jsonb)`, project, flow, p.Revision, string(data))
		if e != nil {
			removalError(w, 500, "storage")
			return
		}
	}
	if p.Applied {
		var cleanup *haTransaction
		if len(p.HANodes) > 0 {
			if s.ReadTask == nil || s.PostTask == nil {
				removalError(w, 409, "incomplete")
				return
			}
			// Empty contributions clear just this Flow. A retry can safely send
			// them again if the response or the final database commit was lost.
			cleanup, e = s.beginHA(r.WithContext(ctx), s.ReadTask, compiledPlanDoc{BundleID: flow, Revision: p.Revision}, p.HANodes)
			if e != nil {
				removalError(w, 409, "incomplete")
				return
			}
		}
		if e = p.execute(ctx); e != nil {
			if cleanup != nil {
				_ = cleanup.finish("rollback")
			}
			removalError(w, 409, "incomplete")
			return
		}
		if cleanup != nil && cleanup.finish("commit") != nil {
			removalError(w, 409, "incomplete")
			return
		}
	}
	if e = finishRemoval(ctx, tx, &p, actor); e != nil || tx.Commit() != nil {
		if p.Applied {
			removalError(w, 409, "incomplete")
		} else {
			removalError(w, 500, "storage")
		}
		return
	}
	response(w, 200, map[string]any{"id": flow, "ok": true})
}

func finishRemoval(ctx context.Context, tx *sql.Tx, p *removalPlan, actor string) error {
	m := p.manifest
	var installed bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass('axottle_flow_configurator') IS NOT NULL`).Scan(&installed); err != nil {
		return err
	}
	if installed {
		if _, err := tx.ExecContext(ctx, `DELETE FROM axottle_flow_configurator WHERE bundle_id=$1`, m.Flow); err != nil {
			return err
		}
	}
	if m.UserID != 0 {
		res, err := tx.ExecContext(ctx, `DELETE FROM service_identities WHERE connection_unit_id=$1 AND connection_id=$2 AND user_id=$3 AND internal_squad_uuid=$4 AND username=$5`, m.Flow, m.Connection, m.UserID, m.Squad, serviceName(m.Flow))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errUnsafeRemoval
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM core_flow_apply_operations WHERE project_id=$1 AND flow_id=$2`, m.Project, m.Flow); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM connection_bundles WHERE project_id=$1 AND id=$2`, m.Project, m.Flow)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errUnsafeRemoval
	}
	audit, _ := json.Marshal(map[string]any{"project_id": m.Project, "applied": p.Applied, "hosts": len(m.Hosts), "templates": len(m.Templates), "profiles": len(m.Profiles), "system_user": m.UserID != 0})
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,metadata_json,category,summary,status,method,path,request_id)
 VALUES('user',$1,'connection_unit.delete','connection_unit',$2,$3::jsonb,'flow','Flow удалён','ok','DELETE',$4,$5)`, actor, m.Flow, string(audit), "/api/v1/connection-units/"+m.Flow, "remove-"+p.Revision[:20])
	return err
}

type removalBinding struct{ Profile, Inbound string }
type removalIndex struct {
	public       map[string]removalBinding
	entry, other map[string]bool
	slugs        map[string]string
}

func indexRemoval(ctx context.Context, tx *sql.Tx, m *removalManifest) (removalIndex, error) {
	idx := removalIndex{public: map[string]removalBinding{}, entry: map[string]bool{}, other: map[string]bool{}, slugs: map[string]string{}}
	var conflict bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM connection_bundles
 WHERE id<>$1 AND lower(left(id,8))=lower(left($1,8)))`, m.Flow).Scan(&conflict); err != nil {
		return idx, err
	}
	if conflict {
		return idx, errUnsafeRemoval
	}
	rows, err := tx.QueryContext(ctx, `SELECT bundle_id,resource_id,resource_type,ownership,version_id=$2,
 coalesce(metadata_json->>'connection_id',''),coalesce(metadata_json->>'role',''),
 coalesce(metadata_json->>'profile_uuid',''),coalesce(metadata_json->>'inbound_uuid',''),
 coalesce(metadata_json->>'name',''),coalesce(metadata_json->>'node_id',''),
 coalesce((SELECT name FROM nodes n WHERE n.id=r.metadata_json->>'node_id' AND n.project_id=$3),'')
 FROM flow_generated_resources r WHERE external_system='remnawave' AND
 (bundle_id=$1 OR resource_type IN ('remnawave_host','remnawave_transit_host'))`, m.Flow, m.Active, m.Project)
	if err != nil {
		return idx, err
	}
	defer rows.Close()
	for rows.Next() {
		var f, id, kind, owner, conn, role, profile, inbound, name, node, nodeName string
		var active bool
		if e := rows.Scan(&f, &id, &kind, &owner, &active, &conn, &role, &profile, &inbound, &name, &node, &nodeName); e != nil {
			return idx, e
		}
		if f != m.Flow {
			idx.other[id] = true
			continue
		}
		if owner != "managed_by_flow_builder" || !remnaUUID.MatchString(id) || conn != "" && conn != m.Connection {
			if active {
				return idx, errUnsafeRemoval
			}
			continue
		}
		switch kind {
		case "remnawave_host":
			if active && role == "standard" && conn == m.Connection && remnaUUID.MatchString(profile) && remnaUUID.MatchString(inbound) {
				idx.public[id] = removalBinding{profile, inbound}
			}
		case "remnawave_config_profile":
			if active {
				if nodeName != "" {
					idx.slugs[id] = strings.ToLower(sanitizeProfileSuffix(nodeName, node))
				}
			}
			if role == "entry" && isAxottleEntryProfileName(name) && conn == m.Connection {
				idx.entry[id] = active || idx.entry[id]
			}
		}
	}
	if err = rows.Err(); err != nil {
		return idx, err
	}
	if len(idx.public) == 0 {
		return idx, errUnsafeRemoval
	}
	return idx, nil
}

func (s *LocalReality) inspectRemoval(ctx context.Context, tx *sql.Tx, p *removalPlan) error {
	m := &p.manifest
	id, base, token, err := s.loadRemnawaveConnection(ctx, s.Database, m.Project)
	if err != nil || token == "" || id == "" {
		return errRemovalRemote
	}
	if p.Resuming && m.Connection != id {
		return errUnsafeRemoval
	}
	m.Connection = id
	p.client = &remnawaveClient{base: base, token: token, http: &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	idx, err := indexRemoval(ctx, tx, m)
	if err != nil {
		return err
	}
	if err = p.inspectDelivery(ctx, idx); err != nil {
		return err
	}
	reg, err := flowstore.LoadSystem(ctx, s.Database, m.Project, id)
	if err != nil {
		return errUnsafeRemoval
	}
	var identities int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM service_identities WHERE connection_unit_id=$1`, m.Flow).Scan(&identities); err != nil {
		return err
	}
	member, registered := reg.Members[m.Flow]
	if !registered {
		if identities != 0 || m.UserID != 0 {
			return errUnsafeRemoval
		}
		return nil
	}
	if identities != 1 || member.Detached || member.Username != serviceName(m.Flow) || len(member.Pending) != 0 {
		return errUnsafeRemoval
	}
	if p.Resuming && (m.Squad != reg.Squad || m.UserID != member.UserID) {
		return errUnsafeRemoval
	}
	m.Squad, m.UserID = reg.Squad, member.UserID
	p.system = &systemAccess{registry: reg, flow: m.Flow}
	a := p.system
	allowed := a.allowed()
	if p.Resuming {
		var u systemUser
		e := p.client.call(ctx, "GET", "/users/by-username/"+member.Username, nil, &u)
		if errors.Is(e, errNoTransitUser) {
			// The final operation may have succeeded before Core received its reply.
			if !p.userGone(ctx) {
				return errUnsafeRemoval
			}
			delete(a.registry.Members, m.Flow)
		} else if e != nil {
			return errRemovalRemote
		}
	}
	current, vless, err := a.verify(ctx, p.client, allowed)
	if err != nil {
		return errUnsafeRemoval
	}
	var keep []string
	for _, in := range current {
		if !slices.Contains(member.Inbounds, in) || slices.Contains(a.union(m.Flow, nil), in) {
			keep = append(keep, in)
			continue
		}
		for k, peer := range reg.Members {
			if k != m.Flow && slices.Contains(peer.Pending, in) {
				keep = append(keep, in)
				break
			}
		}
	}
	if p.Resuming && !slices.Equal(keep, m.Inbounds) {
		return errUnsafeRemoval
	}
	m.Inbounds = keep
	if vless == "" && p.Resuming {
		return nil
	}
	p.Account = member.Username
	var check systemUser
	if e := p.client.call(ctx, "GET", "/users/"+strconv.FormatInt(m.UserID, 10), nil, &check); e != nil {
		return errRemovalRemote
	}
	if check.ID != m.UserID || check.Username != member.Username || !check.belongs(m.Squad) || check.VlessUUID != vless {
		return errUnsafeRemoval
	}
	return p.inspectProfiles(ctx, idx, vless)
}

// Match the exact name that Apply constructs for this profile and exit.
// A common prefix alone could also select manually created hosts.
func (idx removalIndex) generatedHost(h remnaHostSummary, selectors map[string]bool) bool {
	id := h.Inbound.ProfileUUID
	slug := idx.slugs[id]
	if slug == "" || !remnaUUID.MatchString(h.Inbound.InboundUUID) || h.TemplateUUID != "" {
		return false
	}
	for selector := range selectors {
		if !strings.HasPrefix(h.Remark, selector) {
			continue
		}
		name := strings.TrimPrefix(h.Remark, selector)
		if strings.HasSuffix(selector, "d_") {
			return !idx.entry[id] && name == slug
		}
		if !idx.entry[id] {
			return false
		}
		if name == slug {
			return true
		}
		for out, exit := range idx.slugs {
			if !idx.entry[out] && name == slug+"_"+exit {
				return true
			}
		}
	}
	return false
}

func (p *removalPlan) inspectDelivery(ctx context.Context, idx removalIndex) error {
	m := &p.manifest
	hosts, err := p.client.listHosts(ctx)
	if err != nil || hosts == nil {
		return errRemovalRemote
	}
	var catalog struct {
		Templates []struct{ UUID, Name, TemplateType string }
	}
	if err = p.client.call(ctx, "GET", "/subscription-templates", nil, &catalog); err != nil || catalog.Templates == nil {
		return errRemovalRemote
	}
	templateNames := map[string]string{}
	for _, t := range catalog.Templates {
		if t.TemplateType == "XRAY_JSON" && (t.Name == clientTemplateName(m.Flow, ConfiguratorModeInjectHosts) || t.Name == clientTemplateName(m.Flow, ConfiguratorModeServerBalancer)) {
			templateNames[t.UUID] = t.Name
		} else if m.Templates[t.UUID] != "" {
			return errUnsafeRemoval
		}
	}
	prefix := injectHostPrefix(m.Flow)
	owned := map[string]bool{}
	candidates := map[string]bool{}
	for _, h := range hosts {
		b, public := idx.public[h.UUID]
		if public {
			if h.IsHidden || b.Profile != h.Inbound.ProfileUUID || b.Inbound != h.Inbound.InboundUUID || h.VlessRouteID == nil || *h.VlessRouteID != flowVlessRouteID(m.Flow) {
				return errUnsafeRemoval
			}
			if templateNames[h.TemplateUUID] != "" {
				candidates[h.TemplateUUID] = true
			} else if h.TemplateUUID != "" {
				p.Preserved = append(p.Preserved, "custom_template")
			}
		}
		if p.Resuming && m.Hosts[h.UUID] == "" && public {
			return errUnsafeRemoval
		}
	}
	if p.Resuming {
		for id := range m.Templates {
			candidates[id] = true
		}
	}
	// Legacy versions recorded only the public host UUID. A private endpoint
	// also needs the selector in the bound template and a live profile binding.
	selectors := map[string]bool{}
	docs := map[string]string{}
	for id := range candidates {
		if templateNames[id] == "" {
			continue
		}
		if !remnaUUID.MatchString(id) {
			return errUnsafeRemoval
		}
		var doc struct {
			UUID, Name, TemplateType string
			TemplateJSON             map[string]any
		}
		if err = p.client.call(ctx, "GET", "/subscription-templates/"+id, nil, &doc); err != nil {
			return errRemovalRemote
		}
		if doc.UUID != id || doc.Name != templateNames[id] || doc.TemplateType != "XRAY_JSON" || doc.TemplateJSON == nil {
			return errUnsafeRemoval
		}
		docs[id] = removalHash(doc)
		raw, _ := json.Marshal(doc.TemplateJSON)
		for _, kind := range []string{"d_", "r_", "ai_d_", "ai_r_"} {
			if strings.Contains(string(raw), `"pattern":"^`+prefix+kind+`"`) {
				selectors[prefix+kind] = true
			}
		}
	}
	for _, h := range hosts {
		_, public := idx.public[h.UUID]
		if !public {
			if m.Hosts[h.UUID] != "" && (!h.IsHidden || !strings.HasPrefix(h.Remark, prefix)) {
				return errUnsafeRemoval
			}
			if !h.IsHidden || !strings.HasPrefix(h.Remark, prefix) {
				continue
			}
			if !idx.generatedHost(h, selectors) && (!p.Resuming || m.Hosts[h.UUID] == "") {
				return errUnsafeRemoval
			}
		}
		if idx.other[h.UUID] || !remnaUUID.MatchString(h.UUID) || owned[h.UUID] {
			return errUnsafeRemoval
		}
		h.ViewPosition = nil // Remnawave renumbers surviving hosts after a delete.
		hash := removalHash(h)
		if p.Resuming && m.Hosts[h.UUID] != hash {
			return errUnsafeRemoval
		}
		m.Hosts[h.UUID] = hash
		p.Hosts = append(p.Hosts, removalItem{h.UUID, h.Remark, hash})
		owned[h.UUID] = true
	}
	for id := range idx.public {
		if !p.Resuming && !owned[id] {
			return errUnsafeRemoval
		}
	}
	for _, h := range hosts {
		if owned[h.UUID] || h.VlessRouteID == nil {
			continue
		}
		for _, o := range hosts {
			if owned[o.UUID] && o.VlessRouteID != nil && *o.VlessRouteID == *h.VlessRouteID && o.Inbound == h.Inbound {
				return errUnsafeRemoval
			}
		}
	}
	for id, hash := range docs {
		if p.Resuming && m.Templates[id] == "" {
			continue
		}
		used, err := p.templateShared(ctx, id, hosts, owned)
		if err != nil {
			return err
		}
		if used {
			if len(selectors) > 0 || p.Resuming {
				return errUnsafeRemoval
			}
			p.Preserved = append(p.Preserved, "shared_template")
			continue
		}
		if p.Resuming && m.Templates[id] != hash {
			return errUnsafeRemoval
		}
		m.Templates[id] = hash
		p.Templates = append(p.Templates, removalItem{id, templateNames[id], hash})
	}
	sortRemoval(p.Hosts)
	sortRemoval(p.Templates)
	slices.Sort(p.Preserved)
	return nil
}
func sortRemoval(items []removalItem) {
	slices.SortFunc(items, func(a, b removalItem) int { return strings.Compare(a.ID, b.ID) })
}
func (p *removalPlan) templateShared(ctx context.Context, id string, hosts []remnaHostSummary, owned map[string]bool) (bool, error) {
	for _, h := range hosts {
		if h.TemplateUUID == id && !owned[h.UUID] {
			return true, nil
		}
	}
	var squads struct {
		Total          *int
		ExternalSquads []json.RawMessage
	}
	if e := p.client.call(ctx, "GET", "/external-squads", nil, &squads); e != nil || squads.Total == nil || len(squads.ExternalSquads) != *squads.Total {
		return false, errRemovalRemote
	}
	for _, sq := range squads.ExternalSquads {
		if strings.Contains(string(sq), id) {
			return true, nil
		}
	}
	return false, nil
}

func (p *removalPlan) userGone(ctx context.Context) bool {
	var u systemUser
	e := p.client.call(ctx, "GET", "/users/"+strconv.FormatInt(p.manifest.UserID, 10), nil, &u)
	return e != nil && strings.HasPrefix(e.Error(), "HTTP 404 GET /users/") && strings.Contains(e.Error(), "A063")
}

func (p *removalPlan) execute(ctx context.Context) error {
	m := p.manifest
	rw := p.client
	// Retry after any interrupted operation from a fresh inventory. Missing
	// resources are never substituted by an object of the same name.
	for _, h := range p.Hosts {
		if err := rw.deleteHost(ctx, h.ID); err != nil {
			return err
		}
	}
	hosts, err := rw.listHosts(ctx)
	if err != nil || hosts == nil {
		return errRemovalRemote
	}
	for _, h := range hosts {
		if m.Hosts[h.UUID] != "" {
			return errUnsafeRemoval
		}
	}
	for _, t := range p.Templates {
		shared, e := p.templateShared(ctx, t.ID, hosts, nil)
		if e != nil || shared {
			return errUnsafeRemoval
		}
		if e = rw.call(ctx, "DELETE", "/subscription-templates/"+t.ID, nil, nil); e != nil {
			return e
		}
		var catalog struct{ Templates []struct{ UUID string } }
		if rw.call(ctx, "GET", "/subscription-templates", nil, &catalog) != nil || catalog.Templates == nil {
			return errRemovalRemote
		}
		for _, x := range catalog.Templates {
			if x.UUID == t.ID {
				return errUnsafeRemoval
			}
		}
	}
	for _, item := range p.Profiles {
		old, e := rw.getConfigProfile(ctx, item.ID)
		if e != nil || old.UUID != item.ID || old.Name != item.Name || removalHash(old.Config) != item.Hash {
			return errUnsafeRemoval
		}
		if _, e = rw.patchConfigProfile(ctx, item.ID, p.edits[item.ID]); e != nil {
			return e
		}
		fresh, e := rw.getConfigProfile(ctx, item.ID)
		if e != nil || fresh.UUID != item.ID || removalHash(fresh.Config) != removalHash(p.edits[item.ID]) {
			return errUnsafeRemoval
		}
	}
	if p.Account == "" {
		return nil
	}
	a := p.system
	current, _, e := a.verify(ctx, rw, a.allowed())
	if e != nil {
		return e
	}
	if !slices.Equal(current, m.Inbounds) {
		ids := append([]string{}, m.Inbounds...)
		if e = rw.call(ctx, "PATCH", "/internal-squads", map[string]any{"uuid": m.Squad, "inbounds": ids}, nil); e != nil {
			return e
		}
		current, _, e = a.verify(ctx, rw, a.allowed())
		if e != nil || !slices.Equal(current, ids) {
			return errUnsafeRemoval
		}
	}
	var user systemUser
	path := "/users/" + strconv.FormatInt(m.UserID, 10)
	if rw.call(ctx, "GET", path, nil, &user) != nil || user.ID != m.UserID || user.Username != p.Account || !user.belongs(m.Squad) {
		return errUnsafeRemoval
	}
	if rw.call(ctx, "DELETE", path, nil, nil) != nil || !p.userGone(ctx) {
		return errRemovalRemote
	}
	return nil
}
