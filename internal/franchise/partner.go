package franchise

import (
	"context"
	"crypto/hmac"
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

func PartnerDNS(items []Record) DNSInfo {
	cfg, e := coreEdge()
	if e != nil {
		return DNSInfo{}
	}
	info := DNSInfo{cfg.IP, map[string]string{}}
	for _, v := range items {
		if v.Draft.PartnerDomain && domainRE.MatchString(v.Draft.Domain) {
			info.TXT[v.ID] = cfg.txt(v.ID, v.Draft.Domain)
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

func (c edgeSettings) verify(ctx context.Context, dns dnsResolver, id, host string) error {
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
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	records, e := dns.LookupTXT(ctx, "_axottle."+host+".")
	valid := false
	for _, txt := range records {
		if hmac.Equal([]byte(txt), []byte(c.txt(id, host))) {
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
		if ip.Unmap().String() != c.IP {
			return errors.New("Домен указывает на другой сервер. Проверьте записи A и AAAA, отключите проксирование.")
		}
	}
	return nil
}

// Issue a short-lived authorization before the first HTTPS challenge. Until
// publication, the edge only answers that challenge for this name.
func (s Service) approvePartner(ctx context.Context, id string, c Config) (string, error) {
	cfg, e := coreEdge()
	if e != nil {
		return "", errDomain
	}
	if e = cfg.verify(ctx, net.DefaultResolver, id, c.Domain); e != nil {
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
func (s Service) renewPartners(ctx context.Context) {
	cfg, e := coreEdge()
	if e != nil {
		return
	}
	rows, e := s.DB.QueryContext(ctx, `SELECT d.host,d.service,d.squad`+leasedDomain+currentDomain+` AND d.expires<now()+interval '45 minutes' ORDER BY d.expires`)
	if e != nil {
		return
	}
	var hosts [][3]string
	for rows.Next() {
		var v [3]string
		if rows.Scan(&v[0], &v[1], &v[2]) == nil {
			hosts = append(hosts, v)
		}
	}
	rows.Close()
	for _, v := range hosts {
		if ctx.Err() != nil {
			return
		}
		if cfg.verify(ctx, net.DefaultResolver, v[1], v[0]) == nil {
			_, _ = s.DB.ExecContext(ctx, `UPDATE franchise_partner_domains SET expires=now()+interval '60 minutes' WHERE host=$1 AND service=$2 AND squad=$3`, v[0], v[1], v[2])
		}
	}
}
func (s Service) partnerLoop(ctx context.Context) {
	t := time.NewTicker(2 * time.Minute)
	defer t.Stop()
	for {
		s.renewPartners(ctx)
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
func PartnerDNSReady(ctx context.Context, id, host string) bool {
	cfg, err := coreEdge()
	return err == nil && idRE.MatchString(id) && cfg.verify(ctx, net.DefaultResolver, id, host) == nil
}
