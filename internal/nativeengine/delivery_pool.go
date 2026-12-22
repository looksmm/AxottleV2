package nativeengine

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"time"

	"github.com/looksmm/AxottleV2/internal/franchise"
	"github.com/looksmm/AxottleV2/internal/remnapage"
	"github.com/looksmm/AxottleV2/internal/subpage"
	"github.com/looksmm/AxottleV2/internal/subpool"
)

type poolNode struct {
	ID         string        `json:"id"`
	Name       string        `json:"name"`
	IP         string        `json:"ip"`
	Domain     string        `json:"domain"`
	Online     bool          `json:"online"`
	Ready      bool          `json:"ready"`
	Configured bool          `json:"configured"`
	Services   *poolServices `json:"services,omitempty"`
	heartbeat  *time.Time
	enrolled   *time.Time
}
type poolDomain struct {
	Domain    string     `json:"domain"`
	Node      string     `json:"node_id"`
	IP        string     `json:"ip"`
	Kind      string     `json:"kind"`
	State     string     `json:"state"`
	Name      string     `json:"name,omitempty"`
	TXT       string     `json:"txt,omitempty"`
	Checked   *time.Time `json:"checked_at,omitempty"`
	Primary   bool       `json:"can_primary,omitempty"`
	Partner   bool       `json:"can_partner,omitempty"`
	Move      bool       `json:"can_move,omitempty"`
	onGateway bool
}
type poolView struct {
	Project    string       `json:"project_id"`
	Connection string       `json:"connection_id"`
	Revision   string       `json:"revision"`
	Gateway    string       `json:"gateway_ip"`
	Requested  string       `json:"requested_primary,omitempty"`
	Nodes      []poolNode   `json:"nodes"`
	Domains    []poolDomain `json:"domains"`
}
type poolRequest struct {
	Action   string `json:"action"`
	Node     string `json:"node_id"`
	Domain   string `json:"domain"`
	Revision string `json:"revision"`
}

func (p poolView) key() string {
	return "delivery.pool.v1." + remnapage.Hash([]string{p.Project, p.Connection})
}
func (p poolView) node(id string) poolNode {
	for _, n := range p.Nodes {
		if n.ID == id {
			return n
		}
	}
	return poolNode{}
}
func (p poolView) domain(host string) poolDomain {
	for _, d := range p.Domains {
		if d.Domain == host {
			return d
		}
	}
	return poolDomain{}
}
func (p poolView) member(ip string) string {
	for _, n := range p.Nodes {
		if n.IP == ip {
			return n.ID
		}
	}
	if ip != "" && ip == p.Gateway {
		return "gateway"
	}
	return ""
}

// Do not connect to servers or load credentials when opening a tab. Legacy
// domains come from their existing source and do not become pool reservations.
func (a *APIPlane) readPool(ctx context.Context, tx *sql.Tx, pid, cid string, cfg *subpage.Server) (poolView, error) {
	p := poolView{Project: pid, Connection: cid, Nodes: []poolNode{}, Domains: []poolDomain{}}
	edge := a.deliveryDNS(ctx, tx, nil)
	if subpage.ValidServerIP(edge.IP) {
		p.Gateway = edge.IP
	}
	rows, err := tx.QueryContext(ctx, `SELECT n.id,n.name,n.ip,coalesce(n.domain,''),
 coalesce(a.status='online' AND a.last_heartbeat_at>now()-interval '3 minutes' AND a.last_heartbeat_at BETWEEN a.enrolled_at AND now(),false),
 coalesce(a.capabilities_json @> '{"subscription_delivery":true}',false),coalesce(a.id,''),coalesce(a.enrolled_at::text,''),
 CASE WHEN a.last_heartbeat_at BETWEEN a.enrolled_at AND now() THEN a.last_heartbeat_at END,a.enrolled_at
 FROM nodes n LEFT JOIN agents a ON a.node_id=n.id AND a.role='node'
 WHERE n.project_id=$1 AND n.connection_id=$2 AND n.status='active' AND n.node_type='subscription'
 AND n.runtime_mode='subscription_page' AND n.management_mode='axottle_managed' ORDER BY n.name,n.id`, pid, cid)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	var registrations []string
	domains := map[string]poolDomain{}
	for rows.Next() {
		var n poolNode
		var agent, enrolled string
		if err := rows.Scan(&n.ID, &n.Name, &n.IP, &n.Domain, &n.Online, &n.Ready, &agent, &enrolled, &n.heartbeat, &n.enrolled); err != nil {
			return p, err
		}
		n.Ready = n.Online && n.Ready && subpage.ValidServerIP(n.IP)
		n.Configured = cfg != nil && cfg.Target == n.IP && cfg.Domain == n.Domain && (cfg.TargetNodeID == "" || cfg.TargetNodeID == n.ID)
		p.Nodes = append(p.Nodes, n)
		registrations = append(registrations, agent, enrolled)
		if subpage.ValidServerDomain(n.Domain) {
			domains[n.Domain] = poolDomain{Domain: n.Domain, Node: n.ID, IP: n.IP, Kind: "free", State: "unknown"}
		}
	}
	if err = rows.Err(); err != nil {
		return p, err
	}
	var raw []byte
	err = tx.QueryRowContext(ctx, "SELECT value_json FROM system_settings WHERE key=$1", p.key()).Scan(&raw)
	var settings poolSettings
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	if err == nil && json.Unmarshal(raw, &settings) != nil {
		return p, subpage.ErrChanged
	}
	entries := map[string]subpool.Entry{}
	rows, err = tx.QueryContext(ctx, `SELECT value_json FROM system_settings WHERE key LIKE 'delivery.domain.v1.%' AND value_json->>'project'=$1 AND value_json->>'connection'=$2`, pid, cid)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	for rows.Next() {
		var e subpool.Entry
		if err = rows.Scan(&raw); err != nil {
			return p, err
		}
		if json.Unmarshal(raw, &e) != nil || !subpage.ValidServerDomain(e.Domain) {
			return p, subpage.ErrChanged
		}
		entries[e.Domain] = e
		domains[e.Domain] = poolDomain{Domain: e.Domain, Node: e.Node, IP: e.IP, TXT: e.TXT, Kind: "free", State: "dns"}
	}
	if err = rows.Err(); err != nil {
		return p, err
	}
	rows, err = tx.QueryContext(ctx, `SELECT x.doc->>'Domain',coalesce(x.doc->>'Name',''),x.kind,s.id
 FROM franchise_services s CROSS JOIN LATERAL (VALUES(s.draft,'draft'),(s.live,'partner')) x(doc,kind)
 WHERE s.project_id=$1 AND x.doc->>'Connection'=$2 AND x.doc->>'Domain'<>'' AND x.doc->>'PartnerDomain'='true' ORDER BY x.kind,s.id`, pid, cid)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	var records []franchise.Record
	for rows.Next() {
		var d poolDomain
		var id string
		if err = rows.Scan(&d.Domain, &d.Name, &d.Kind, &id); err != nil {
			return p, err
		}
		if !subpage.ValidServerDomain(d.Domain) {
			continue
		}
		d.IP, d.Node, d.State = p.Gateway, p.member(p.Gateway), "unknown"
		if e, ok := entries[d.Domain]; ok && e.IP == d.IP {
			d.TXT = e.TXT
			if e.Node == "gateway" || p.node(e.Node).IP == d.IP {
				d.Node = e.Node
			}
		}
		if d.TXT == "" && d.Kind == "draft" {
			records = append(records, franchise.Record{ID: id, Project: pid, Draft: franchise.Config{Domain: d.Domain, Connection: cid, PartnerDomain: true}})
		}
		domains[d.Domain] = d
	}
	if err = rows.Err(); err != nil {
		return p, err
	}
	if len(records) > 0 {
		edge = a.deliveryDNS(ctx, tx, records)
		for _, rec := range records {
			if d := domains[rec.Draft.Domain]; d.Kind == "draft" {
				d.TXT = edge.TXT[rec.ID]
				domains[d.Domain] = d
			}
		}
	}
	// An unpublished replacement can leave a claim for the previous name.
	// The host stays reserved even if it is absent from both draft and live.
	bound := map[string]bool{}
	if len(entries) > 0 {
		rows, err = tx.QueryContext(ctx, `SELECT value_json->>'node' FROM system_settings WHERE key LIKE 'delivery.sub.v1.%' AND value_json->>'node' IN
 (SELECT id FROM nodes WHERE project_id=$1 AND connection_id=$2)`, pid, cid)
		if err != nil {
			return p, err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				return p, err
			}
			bound[id] = true
		}
		if err = rows.Err(); err != nil {
			return p, err
		}
		rows, err = tx.QueryContext(ctx, `SELECT substring(c.resource from 6) FROM franchise_claims c
  JOIN system_settings x ON x.key='delivery.domain.v1.'||substring(c.resource from 6)
  WHERE c.resource LIKE 'host:%' AND x.value_json->>'project'=$1 AND x.value_json->>'connection'=$2`, pid, cid)
		if err != nil {
			return p, err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			if err = rows.Scan(&name); err != nil {
				return p, err
			}
			if d := domains[name]; d.Kind == "free" {
				d.Kind = "alias"
				domains[name] = d
			}
		}
		if err = rows.Err(); err != nil {
			return p, err
		}
	}
	if cfg != nil {
		domains[cfg.Domain] = poolDomain{Domain: cfg.Domain, IP: cfg.Target, Node: p.member(cfg.Target), Kind: "main", State: "unknown"}
	}
	for _, d := range domains {
		n := p.node(d.Node)
		d.onGateway = d.IP != "" && d.IP == p.Gateway
		e := entries[d.Domain]
		if e.Domain == "" || !samePoolEntry(e, d) {
			e = settings.Checks[d.Domain]
		}
		if samePoolEntry(e, d) && !e.CheckedAt.IsZero() {
			d.Checked = &e.CheckedAt
			d.State = "dns"
			if age := time.Since(e.VerifiedAt); age >= 0 && age < poolCheckTTL && !e.CheckedAt.After(time.Now()) {
				d.State = "https"
				if e.HTTPS || (d.Kind == "free" || d.Kind == "draft") && d.IP == p.Gateway {
					d.State = "ready"
				}
				if d.Kind == "free" && !e.HTTPS && d.IP != p.Gateway && n.Domain != d.Domain {
					d.State = "gateway"
				}
			}
		}
		if d.Kind == "draft" && d.TXT == "" {
			d.State = "gateway"
		}
		if d.Node == "gateway" && d.IP != p.Gateway || d.Node != "" && d.Node != "gateway" && (!n.Ready || n.IP != d.IP) {
			d.State = "offline"
		}
		if d.Kind == "free" {
			d.Move = entries[d.Domain].Domain != "" && (n.Domain != d.Domain || e.Initial && !bound[d.Node] && !e.HTTPS && settings.Requested != d.Domain)
			d.Partner = d.State == "ready" && d.onGateway && e.Ready() && franchise.ValidatePartnerHost(d.Domain) == nil
			d.Primary = d.State == "ready" && n.Ready && n.Domain == d.Domain && e.HTTPS && !d.onGateway
			if settings.Requested == d.Domain && n.Domain == d.Domain {
				p.Requested = d.Domain
			}
		}
		p.Domains = append(p.Domains, d)
	}
	sort.Slice(p.Domains, func(i, j int) bool { return p.Domains[i].Domain < p.Domains[j].Domain })
	p.Revision = remnapage.Hash([]any{p, registrations, settings.Version, cfg})
	return p, nil
}

func samePoolEntry(e subpool.Entry, d poolDomain) bool {
	return e.Domain == d.Domain && e.IP == d.IP && e.Node == d.Node && e.TXT == d.TXT
}

type poolSettings struct {
	Requested string                   `json:"requested,omitempty"`
	Checks    map[string]subpool.Entry `json:"checks,omitempty"`
	Version   string                   `json:"version"`
}

type poolResolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
	LookupTXT(context.Context, string) ([]string, error)
}

// Only the IP of a registered node or the installed gateway can be used.
// A partner can receive a certificate only through the usual franchise bind.
func checkPoolDomain(ctx context.Context, d poolDomain, resolver poolResolver, https func(context.Context, string, string) bool) subpool.Entry {
	e := subpool.Entry{Domain: d.Domain, Node: d.Node, IP: d.IP, TXT: d.TXT, CheckedAt: time.Now().UTC()}
	if !subpage.ValidServerIP(d.IP) || !subpage.ValidServerDomain(d.Domain) {
		return e
	}
	if d.Kind == "draft" && d.TXT == "" {
		return e
	}
	if d.TXT != "" {
		txt, err := resolver.LookupTXT(ctx, "_axottle."+d.Domain+".")
		if err != nil || !slices.Contains(txt, d.TXT) {
			return e
		}
	}
	addrs, err := resolver.LookupNetIP(ctx, "ip", d.Domain+".")
	if err != nil || len(addrs) == 0 {
		return e
	}
	for _, addr := range addrs {
		if addr.Unmap().String() != d.IP {
			return e
		}
	}
	e.VerifiedAt = e.CheckedAt
	if d.Kind == "main" || d.Kind == "partner" || d.Kind == "free" && !d.onGateway {
		e.HTTPS = https(ctx, d.IP, d.Domain)
	}
	return e
}

func poolCertificate(ctx context.Context, ip, host string) bool {
	d := tls.Dialer{Config: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip, "443"))
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func (a *APIPlane) deliveryPool(w http.ResponseWriter, r *http.Request, op *Operator, pid, cid string, cfg *subpage.Server) {
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	var req poolRequest
	if r.Method == "POST" {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		dec.DisallowUnknownFields()
		if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || !subpage.ValidServerDomain(req.Domain) || len(req.Domain) > 244 || req.Revision == "" || !slices.Contains([]string{"add", "check", "move", "primary"}, req.Action) {
			fail(400, "Проверьте домен и выбранное действие.")
			return
		}
	}
	read, err := a.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		storageFailure(w)
		return
	}
	p, err := a.readPool(ctx, read, pid, cid, cfg)
	if err == nil && r.Method == "GET" {
		// Observations are not configuration. A heartbeat or a new check must
		// not invalidate a pending domain assignment.
		err = p.readServices(ctx, read, cfg)
		if err == nil {
			a.delivery.pool.apply(ctx, read, &p, cfg, time.Now())
		}
	}
	read.Rollback()
	if err != nil {
		storageFailure(w)
		return
	}
	if r.Method == "GET" {
		writeJSON(w, 200, p)
		return
	}
	conflict := func() {
		fail(409, "Назначение или доступность изменились. Обновите пул и проверьте домен.")
	}
	if req.Revision != p.Revision {
		conflict()
		return
	}
	var observed subpool.Entry
	if req.Action == "check" {
		d := p.domain(req.Domain)
		if d.Domain == "" || d.Node != req.Node || !subpage.ValidServerIP(d.IP) {
			conflict()
			return
		}
		checkCtx, stop := context.WithTimeout(ctx, 8*time.Second)
		observed = checkPoolDomain(checkCtx, d, net.DefaultResolver, poolCertificate)
		stop()
	}
	// DNS and certificate I/O never runs under a database lock.
	if err = a.writePool(ctx, pid, cid, req, observed); err != nil {
		if errors.Is(err, subpage.ErrChanged) || errors.Is(err, franchise.ErrConflict) {
			conflict()
			return
		}
		storageFailure(w)
		return
	}
	a.recordAudit(ctx, op, "subscription.pool."+req.Action, "subscription_domain", cid, req.Domain, "Обновление пула выдачи", true)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func writePoolJSON(ctx context.Context, tx *sql.Tx, key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO system_settings(key,value_json,updated_at) VALUES($1,$2::jsonb,clock_timestamp())
 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=excluded.updated_at`, key, string(raw))
	return err
}
func (a *APIPlane) writePool(ctx context.Context, pid, cid string, req poolRequest, observed subpool.Entry) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	key := poolView{Project: pid, Connection: cid}.key()
	if _, err = lockDelivery(ctx, tx, key); err != nil {
		return err
	}
	entry, err := subpool.Read(ctx, tx, req.Domain, true)
	if err != nil {
		return subpage.ErrChanged
	}
	if entry.Domain != "" && (entry.Project != pid || entry.Connection != cid) {
		return subpage.ErrChanged
	}
	var base string
	if err = tx.QueryRowContext(ctx, "SELECT api_url FROM remnawave_connections WHERE project_id=$1 AND id=$2 FOR SHARE", pid, cid).Scan(&base); err != nil {
		return subpage.ErrChanged
	}
	if req.Node != "" && req.Node != "gateway" {
		var id string
		err = tx.QueryRowContext(ctx, "SELECT id FROM nodes WHERE id=$1 AND project_id=$2 AND connection_id=$3 FOR UPDATE", req.Node, pid, cid).Scan(&id)
		if err != nil {
			return subpage.ErrChanged
		}
	}
	cfg, err := subpage.LoadServer(pid, cid)
	if err != nil {
		return err
	}
	p, err := a.readPool(ctx, tx, pid, cid, cfg)
	if err != nil {
		return err
	}
	if p.Revision != req.Revision {
		return subpage.ErrChanged
	}
	var s poolSettings
	var raw []byte
	err = tx.QueryRowContext(ctx, "SELECT value_json FROM system_settings WHERE key=$1", key).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && json.Unmarshal(raw, &s) != nil {
		return subpage.ErrChanged
	}
	s.Version = randomHex(16)
	d, n := p.domain(req.Domain), p.node(req.Node)
	if req.Action == "move" && d.Move && d.Node != req.Node && entry.Initial && p.node(d.Node).Domain == d.Domain {
		// Only release the name that this pool set on a blank SUB. Any binding,
		// installed certificate or certificate check makes the operation ineligible.
		c := subpage.Server{Project: pid, Connection: cid, SetupNode: d.Node}
		version, err := lockDelivery(ctx, tx, bindingKey(&c))
		if err != nil || version != "" {
			return subpage.ErrChanged
		}
		res, err := tx.ExecContext(ctx, `UPDATE nodes SET domain='' WHERE id=$1 AND domain=$2 AND project_id=$3 AND connection_id=$4 AND ip=$5
    AND status='active' AND runtime_mode='subscription_page' AND cert_not_after IS NULL AND cert_checked_at IS NULL`, d.Node, d.Domain, pid, cid, d.IP)
		if err != nil {
			return err
		}
		if count, _ := res.RowsAffected(); count != 1 {
			return subpage.ErrChanged
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM node_domains WHERE node_id=$1 AND domain=$2 AND cert_not_after IS NULL AND cert_checked_at IS NULL`, d.Node, d.Domain); err != nil {
			return err
		}
	}
	if req.Action != "check" || d.Kind == "free" {
		var taken bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT FROM franchise_services WHERE draft->>'Domain'=$1 OR live->>'Domain'=$1
 UNION ALL SELECT FROM franchise_claims WHERE resource='host:'||$1
 UNION ALL SELECT FROM nodes WHERE domain=$1 AND status<>'removed' AND id<>$2
 UNION ALL SELECT FROM node_domains nd JOIN nodes ndn ON ndn.id=nd.node_id WHERE nd.domain=$1 AND nd.node_id<>$2 AND ndn.status<>'removed')`, req.Domain, req.Node).Scan(&taken)
		if err != nil {
			return err
		}
		if taken {
			return subpage.ErrChanged
		}
	}
	switch req.Action {
	case "add", "move":
		if req.Action == "add" && (d.Domain != "" || entry.Domain != "") || req.Action == "move" && (!d.Move || d.Node == req.Node || entry.Domain == "") {
			return subpage.ErrChanged
		}
		file, err := subpage.ConfiguredServer()
		if err != nil || file != nil && file.Domain == req.Domain || subscriptionPanelURL(subpage.Server{Domain: req.Domain}, base) == "" {
			return subpage.ErrChanged
		}
		ip := n.IP
		if req.Node == "gateway" && p.Gateway != "" && p.member(p.Gateway) == "gateway" {
			ip = p.Gateway
		} else if !n.Ready || n.ID == "" || file != nil && file.Origin == ip {
			return subpage.ErrChanged
		}
		if !subscriptionTLD.MatchString(req.Domain) || ip == p.Gateway && franchise.ValidatePartnerHost(req.Domain) != nil {
			return subpage.ErrChanged
		}
		initial := n.ID != "" && n.Domain == "" && n.IP != p.Gateway
		if initial {
			// The existing sync_primary_node_domain trigger creates node_domains.
			if _, err = tx.ExecContext(ctx, "UPDATE nodes SET domain=$2 WHERE id=$1", n.ID, req.Domain); err != nil {
				return err
			}
		}
		entry = subpool.Entry{Initial: initial, Domain: req.Domain, Node: req.Node, IP: ip, TXT: "axottle=" + randomHex(16), Project: pid, Connection: cid}
		if err = writePoolJSON(ctx, tx, subpool.Key(req.Domain), entry); err != nil {
			return err
		}
	case "check":
		if d.Domain == "" || d.Node != req.Node || d.Domain != observed.Domain || d.IP != observed.IP || d.Node != observed.Node || d.TXT != observed.TXT {
			return subpage.ErrChanged
		}
		if entry.Domain != "" && samePoolEntry(entry, d) {
			entry.VerifiedAt, entry.CheckedAt, entry.HTTPS = observed.VerifiedAt, observed.CheckedAt, observed.HTTPS
			if err = writePoolJSON(ctx, tx, subpool.Key(req.Domain), entry); err != nil {
				return err
			}
		} else {
			if s.Checks == nil {
				s.Checks = map[string]subpool.Entry{}
			}
			for h := range s.Checks {
				if p.domain(h).Domain == "" {
					delete(s.Checks, h)
				}
			}
			s.Checks[d.Domain] = observed
		}
	case "primary":
		if !d.Primary || req.Node != d.Node {
			return subpage.ErrChanged
		}
		// SUB_PUBLIC_DOMAIN belongs to Remnawave. A prepared change is not
		// evidence that upstream links or the running controller have changed.
		s.Requested = d.Domain
	default:
		return subpage.ErrChanged
	}
	if err = writePoolJSON(ctx, tx, key, s); err != nil {
		return err
	}
	return tx.Commit()
}
