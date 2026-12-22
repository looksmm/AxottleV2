package franchise

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2/internal/subpool"
)

const edgePath = "/franchise-store/domains"
const askPath = "/internal/franchise-tls"

type edgeSettings struct{ IP, Key string }

func edgeConfig(path string) (edgeSettings, error) {
	if f := os.Getenv("AXOTTLE_FRANCHISE_EDGE"); f != "" {
		path = f
	}
	var cfg edgeSettings
	text, e := readSecret(path)
	if e != nil || json.Unmarshal([]byte(text), &cfg) != nil || len(cfg.Key) < 32 {
		return edgeSettings{}, errDomain
	}
	if addr, e := netip.ParseAddr(cfg.IP); e != nil || !addr.Is4() || !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return edgeSettings{}, errDomain
	}
	return cfg, nil
}
func coreEdge() (edgeSettings, error) { return edgeConfig("/etc/axottle/franchise-edge.json") }

type DNSInfo struct {
	IP  string
	TXT map[string]string
}

type partnerHost struct {
	project, connection, service, domain string
}

func (h partnerHost) matches(cfg edgeSettings, e subpool.Entry) bool {
	return e.Domain == h.domain && e.Project == h.project && e.Connection == h.connection && e.IP == cfg.IP
}

// A history restore may also select a new address. Editing the rest of a
// saved draft must not depend on the age of its initial DNS check.
func selectsDomain(previous, next Config) bool {
	return next.Domain != "" && (next.Domain != previous.Domain || next.Connection != previous.Connection ||
		next.PartnerDomain != previous.PartnerDomain)
}

// The pool and franchise drafts use the same per-host lock, including
// hosts that have not yet been added to the pool. Assignment is exclusive
// across projects, even before a franchise is published.
func selectPoolDomain(ctx context.Context, tx *sql.Tx, project, id string, c Config) error {
	entry, err := subpool.Read(ctx, tx, c.Domain, true)
	if err != nil {
		return ErrConflict
	}
	if entry.Domain == "" {
		return nil
	}
	cfg, err := coreEdge()
	host := partnerHost{project, c.Connection, id, c.Domain}
	if err != nil || !c.PartnerDomain || !host.matches(cfg, entry) {
		return errTaken
	}
	if !entry.Ready() {
		return errors.New("Повторите проверку DNS в разделе «Агенты и домены» и выберите домен снова.")
	}
	var occupied bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT FROM franchise_services WHERE id<>$1 AND (draft->>'Domain'=$2 OR live->>'Domain'=$2)
 UNION ALL SELECT FROM franchise_claims WHERE service<>$1 AND resource='host:'||$2)`, id, c.Domain).Scan(&occupied); err != nil {
		return ErrUnavailable
	}
	if occupied {
		return errTaken
	}
	return nil
}

// Freshness limits initial selection only. Publication and renewals always
// verify the current DNS using the same TXT as the original assignment.
func (h partnerHost) txt(cfg edgeSettings, e subpool.Entry) string {
	if e.Domain == "" {
		return cfg.txt(h.service, h.domain)
	}
	if !h.matches(cfg, e) {
		return ""
	}
	return e.TXT
}

func PartnerDNS(ctx context.Context, q domainQuery, items []Record) DNSInfo {
	cfg, e := coreEdge()
	if e != nil {
		return DNSInfo{}
	}
	info := DNSInfo{cfg.IP, map[string]string{}}
	var hosts []string
	for _, v := range items {
		if v.Draft.PartnerDomain && domainRE.MatchString(v.Draft.Domain) {
			hosts = append(hosts, v.Draft.Domain)
		}
	}
	entries, err := subpool.ReadMany(ctx, q, hosts)
	if err != nil {
		return info
	}
	for _, v := range items {
		if !v.Draft.PartnerDomain || !domainRE.MatchString(v.Draft.Domain) {
			continue
		}
		h := partnerHost{v.Project, v.Draft.Connection, v.ID, v.Draft.Domain}
		if challenge := h.txt(cfg, entries[h.domain]); challenge != "" {
			info.TXT[v.ID] = challenge
		}
	}
	return info
}
func (c edgeSettings) txt(id, host string) string {
	return "axottle=" + sign(c.Key, []byte("txt/"+id+"/"+host))[:32]
}
func (c edgeSettings) proof(id, host, squad string) string {
	return sign(c.Key, []byte("verify/"+id+"/"+host+"/"+squad))
}

type dnsResolver interface {
	LookupTXT(context.Context, string) ([]string, error)
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

// ValidatePartnerHost shares the domain and managed-zone rules between
// the pool and the final partner verification.
func ValidatePartnerHost(host string) error {
	if !domainRE.MatchString(host) || len(host) > 244 {
		return errors.New("Проверьте имя домена партнёра.")
	}
	if f := os.Getenv("AXOTTLE_FRANCHISE_ZONES"); f != "" {
		raw, e := os.ReadFile(f)
		var zones []zone
		if e != nil || json.Unmarshal(raw, &zones) != nil || len(zones) == 0 {
			return errDomain
		}
		for _, z := range zones {
			if host == z.Suffix || strings.HasSuffix(host, "."+z.Suffix) {
				return errors.New("Для управляемой зоны отключите режим домена партнёра.")
			}
		}
	}
	return nil
}

func (h partnerHost) verify(ctx context.Context, dns dnsResolver, cfg edgeSettings, entry subpool.Entry) error {
	host, expected := h.domain, h.txt(cfg, entry)
	if expected == "" {
		return errDomain
	}
	if err := ValidatePartnerHost(host); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	records, e := dns.LookupTXT(ctx, "_axottle."+host+".")
	valid := false
	for _, txt := range records {
		if hmac.Equal([]byte(txt), []byte(expected)) {
			valid = true
		}
	}
	if e != nil || !valid {
		return errors.New("Нет подтверждающей TXT-записи для этой франшизы. Сверьте значение и дождитесь обновления DNS.")
	}
	ips, e := dns.LookupNetIP(ctx, "ip", host+".")
	if e != nil || len(ips) == 0 {
		return errors.New("Не удалось получить адрес домена партнёра.")
	}
	for _, ip := range ips {
		if ip.Unmap().String() != cfg.IP {
			return errors.New("Домен указывает на другой сервер. Проверьте записи A и AAAA, отключите проксирование.")
		}
	}
	return nil
}

func (h partnerHost) verifyCurrent(ctx context.Context, q deliveryQuery, dns dnsResolver) (edgeSettings, error) {
	cfg, e := coreEdge()
	if e != nil || !idRE.MatchString(h.service) {
		return edgeSettings{}, errDomain
	}
	entry, e := subpool.Read(ctx, q, h.domain, false)
	if e != nil {
		return edgeSettings{}, ErrUnavailable
	}
	return cfg, h.verify(ctx, dns, cfg, entry)
}

// Issue a short-lived authorization before the first HTTPS challenge. Until
// publication, the edge only answers that challenge for this name.
func (s Service) approvePartner(ctx context.Context, pid, id string, c Config, dns dnsResolver) (string, error) {
	h := partnerHost{pid, c.Connection, id, c.Domain}
	cfg, e := h.verifyCurrent(ctx, s.DB, dns)
	if e != nil {
		return "", e
	}
	res, e := s.DB.ExecContext(ctx, `INSERT INTO franchise_partner_domains(host,service,squad,expires)
 SELECT $1,$2,$3,now()+interval '10 minutes' WHERE NOT EXISTS (SELECT FROM franchise_claims WHERE resource='host:'||$1 AND service<>$2)
 ON CONFLICT(host) DO UPDATE SET service=$2,squad=$3,expires=CASE WHEN franchise_partner_domains.service=$2 THEN greatest(franchise_partner_domains.expires,excluded.expires) ELSE excluded.expires END
 WHERE franchise_partner_domains.service=$2 OR franchise_partner_domains.expires<=now()`, c.Domain, id, c.External)
	if e != nil {
		return "", ErrUnavailable
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", errTaken
	}
	return cfg.proof(id, c.Domain, c.External), nil
}

type edgeGrant struct {
	External, Proof string
	Expires         int64
	Live            bool
}

const currentDomain = `(s.live->>'Domain'=d.host AND s.live->>'External'=d.squad AND s.live->>'PartnerDomain'='true')`
const leasedDomain = ` FROM franchise_partner_domains d JOIN franchise_services s ON s.id=d.service WHERE s.deletion IS NULL AND `

func (s Service) edgeList(w http.ResponseWriter, r *http.Request) {
	cfg, e := coreEdge()
	w.Header().Set("Cache-Control", "private, no-store")
	if e != nil || s.DB == nil || r.Method != "GET" || !hmac.Equal([]byte(r.Header.Get("X-Axottle-Edge")), []byte(cfg.Key)) {
		http.NotFound(w, r)
		return
	}
	rows, e := s.DB.QueryContext(r.Context(), `SELECT d.host,d.service,d.squad,extract(epoch from d.expires)::bigint,coalesce(`+currentDomain+`,false)`+leasedDomain+`d.expires>now()`)
	if e != nil {
		w.WriteHeader(503)
		return
	}
	defer rows.Close()
	data := map[string]edgeGrant{}
	for rows.Next() {
		var v edgeGrant
		var host, id string
		if rows.Scan(&host, &id, &v.External, &v.Expires, &v.Live) != nil {
			w.WriteHeader(503)
			return
		}
		v.Proof = cfg.proof(id, host, v.External)
		data[host] = v
	}
	if rows.Err() != nil {
		w.WriteHeader(503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}
func (s Service) renewPartners(ctx context.Context, dns dnsResolver) {
	cfg, e := coreEdge()
	if e != nil {
		return
	}
	rows, e := s.DB.QueryContext(ctx, `SELECT d.host,d.service,d.squad,s.project_id,coalesce(s.live->>'Connection','')`+leasedDomain+currentDomain+` AND d.expires<now()+interval '45 minutes' ORDER BY d.expires`)
	if e != nil {
		return
	}
	type lease struct {
		partnerHost
		squad string
	}
	var leases []lease
	var hosts []string
	for rows.Next() {
		var v lease
		if rows.Scan(&v.domain, &v.service, &v.squad, &v.project, &v.connection) == nil {
			leases = append(leases, v)
			hosts = append(hosts, v.domain)
		}
	}
	rows.Close()
	entries, err := subpool.ReadMany(ctx, s.DB, hosts)
	if err != nil {
		return
	}
	for _, v := range leases {
		if ctx.Err() != nil {
			return
		}
		if v.verify(ctx, dns, cfg, entries[v.domain]) == nil {
			_, _ = s.DB.ExecContext(ctx, `UPDATE franchise_partner_domains SET expires=now()+interval '60 minutes' WHERE host=$1 AND service=$2 AND squad=$3`, v.domain, v.service, v.squad)
		}
	}
}
func (s Service) partnerLoop(ctx context.Context) {
	t := time.NewTicker(2 * time.Minute)
	defer t.Stop()
	for {
		s.renewPartners(ctx, net.DefaultResolver)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Refresh once per gateway. SNI checks normally require only a local lookup.
// On misses coalesce refreshes so arbitrary ClientHellos cannot fan out to Core.
type edgeRegistry struct {
	store, key  string
	mu          sync.RWMutex
	table       map[string]edgeGrant
	at, attempt time.Time
}

func (g *edgeRegistry) refresh(ctx context.Context) {
	g.mu.Lock()
	if time.Since(g.attempt) < time.Second {
		g.mu.Unlock()
		return
	}
	started := time.Now()
	g.attempt = started
	g.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "GET", g.store+edgePath, nil)
	if e != nil {
		return
	}
	req.Header.Set("X-Axottle-Edge", g.key)
	res, e := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if e != nil {
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return
	}
	// A pending challenge explicitly carries Live=false. Missing or malformed
	// grants must not replace the previous snapshot or extend its lifetime.
	var grants map[string]struct {
		External, Proof string
		Expires         int64
		Live            *bool
	}
	if !readProviderJSON(res, 4<<20, &grants) || grants == nil {
		return
	}
	next := make(map[string]edgeGrant, len(grants))
	now := time.Now().Unix()
	for host, v := range grants {
		if len(host) > 244 || !domainRE.MatchString(host) || !uuidRE.MatchString(v.External) ||
			v.Live == nil || v.Expires <= 0 || len(v.Proof) != 64 {
			return
		}
		if _, err := hex.DecodeString(v.Proof); err != nil {
			return
		}
		// Core selects unexpired leases. One may expire in transit.
		if v.Expires > now {
			next[host] = edgeGrant{External: v.External, Proof: v.Proof, Expires: v.Expires, Live: *v.Live}
		}
	}
	g.mu.Lock()
	// The request timeout exceeds the refresh cooldown. Measure freshness
	// from request start so an older reply cannot supersede a newer one.
	if ctx.Err() == nil && started.After(g.at) {
		g.table = next
		g.at = started
	}
	g.mu.Unlock()
}
func (g *edgeRegistry) lookup(ctx context.Context, host string) (edgeGrant, bool) {
	if g == nil || len(host) > 253 || !domainRE.MatchString(host) {
		return edgeGrant{}, false
	}
	for i := 0; i <= 1; i++ {
		g.mu.RLock()
		v, ok := g.table[host]
		fresh := time.Since(g.at) < time.Minute
		g.mu.RUnlock()
		if ok && fresh && v.Expires > time.Now().Unix() && len(v.Proof) == 64 && uuidRE.MatchString(v.External) {
			return v, true
		}
		if i == 0 {
			g.refresh(ctx)
		}
	}
	return edgeGrant{}, false
}
func startEdge(ctx context.Context, store string) *edgeRegistry {
	cfg, e := edgeConfig("/conf/edge.json")
	if e != nil || store == "" {
		return nil
	}
	g := &edgeRegistry{store: store, key: cfg.Key}
	go func() {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			g.refresh(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return g
}

// PartnerDNSReady only reads DNS. It cannot grant a certificate, reserve a
// hostname, modify a zone or make an unpublished service public.
func PartnerDNSReady(ctx context.Context, q deliveryQuery, project, connection, id, host string) bool {
	h := partnerHost{project, connection, id, host}
	_, err := h.verifyCurrent(ctx, q, net.DefaultResolver)
	return err == nil
}
