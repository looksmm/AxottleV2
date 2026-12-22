package franchise

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/subpool"
)

type edgeFixture struct {
	txt string
	ips []netip.Addr
}

func (d edgeFixture) LookupTXT(_ context.Context, host string) ([]string, error) {
	if host != "_axottle.sub.example.org." {
		return nil, errDNS
	}
	return []string{d.txt}, nil
}
func (d edgeFixture) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return d.ips, nil
}
func TestPartnerDelegation(t *testing.T) {
	t.Setenv("AXOTTLE_FRANCHISE_ZONES", "")
	cfg := edgeSettings{IP: "192.0.2.1", Key: strings.Repeat("x", 64)}
	const host = "sub.example.org"
	c := edgeFixture{cfg.txt("one", host), []netip.Addr{netip.MustParseAddr(cfg.IP)}}
	h := partnerHost{"project", "rw", "one", host}
	if e := h.verify(t.Context(), c, cfg, subpool.Entry{}); e != nil {
		t.Fatal(e)
	}
	other := h
	other.service = "two"
	if other.verify(t.Context(), c, cfg, subpool.Entry{}) == nil {
		t.Fatal("cross-service proof")
	}
	c.ips = append(c.ips, netip.MustParseAddr("2001:db8::1"))
	if h.verify(t.Context(), c, cfg, subpool.Entry{}) == nil {
		t.Fatal("mixed origins")
	}
}

func TestPoolPartnerTXT(t *testing.T) {
	t.Setenv("AXOTTLE_FRANCHISE_ZONES", "")
	cfg := edgeSettings{IP: "11.22.33.44", Key: strings.Repeat("x", 64)}
	h := partnerHost{"project", "rw", "one", "sub.example.org"}
	entry := subpool.Entry{Project: h.project, Connection: h.connection, Node: "sub", Domain: h.domain,
		IP: cfg.IP, TXT: "axottle=fixture", VerifiedAt: time.Now().Add(-time.Hour)}
	dns := edgeFixture{entry.TXT, []netip.Addr{netip.MustParseAddr(cfg.IP)}}
	before := Config{Name: "Shop", Connection: h.connection, Domain: h.domain, PartnerDomain: true}
	after := before
	after.Name = "Edited"
	if entry.Ready() || selectsDomain(before, after) || h.txt(cfg, entry) != entry.TXT || h.verify(t.Context(), dns, cfg, entry) != nil {
		t.Fatal("an existing domain must be able to renew with its original pool TXT")
	}
	for _, prior := range []Config{
		{},
		{Connection: "other", Domain: h.domain, PartnerDomain: true},
		{Connection: h.connection, Domain: h.domain},
		{Connection: h.connection, Domain: "other.example.org", PartnerDomain: true},
	} {
		if !selectsDomain(prior, after) {
			t.Fatal("a new domain assignment skipped its initial DNS check")
		}
	}
	for _, change := range []func(*subpool.Entry){
		func(e *subpool.Entry) { e.Project = "other" },
		func(e *subpool.Entry) { e.Connection = "other" },
		func(e *subpool.Entry) { e.Domain = "other.example.org" },
		func(e *subpool.Entry) { e.IP = "11.22.33.45" },
		func(e *subpool.Entry) { e.TXT = "" },
	} {
		bad := entry
		change(&bad)
		if h.txt(cfg, bad) != "" || h.verify(t.Context(), dns, cfg, bad) == nil {
			t.Fatal("accepted TXT outside its assigned scope")
		}
	}
	dns.txt = cfg.txt(h.service, h.domain)
	if h.verify(t.Context(), dns, cfg, entry) == nil {
		t.Fatal("legacy TXT replaced the assigned challenge")
	}
}

func TestPoolFranchisePostgres(t *testing.T) {
	s := paidJourneyService(t)
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE system_settings (LIKE public.system_settings INCLUDING ALL)")
	exec("INSERT INTO projects(id,name) VALUES ('p','Sandbox'),('other','Other')")
	s.Resolve = func(_ context.Context, _, conn string) (string, string, string, error) {
		return conn, deliveryTestBase, "fixture", nil
	}
	edge := edgeSettings{IP: "11.22.33.44", Key: strings.Repeat("x", 64)}
	file := t.TempDir() + "/edge.json"
	if err := os.WriteFile(file, Encode(edge), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXOTTLE_FRANCHISE_EDGE", file)
	t.Setenv("AXOTTLE_FRANCHISE_ZONES", "")
	c := Config{Name: "Shop", Domain: "sub.example.org", PartnerDomain: true, Connection: "rw", External: external}
	e := subpool.Entry{Project: "p", Connection: c.Connection, Node: "sub", Domain: c.Domain, IP: edge.IP,
		TXT: "axottle=fixture", VerifiedAt: time.Now().Add(-time.Minute)}
	put := func(v subpool.Entry) {
		exec(`INSERT INTO system_settings(key,value_json) VALUES($1,$2)
 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json`, subpool.Key(c.Domain), Encode(v))
	}
	reject := func(draft Config) {
		t.Helper()
		if _, err := s.Change(ctx, "p", "owner", "save", Change{Project: "p", Draft: draft}); err == nil {
			t.Fatal("reserved or unverified domain was assigned")
		}
	}
	for i := 0; i < 2; i++ {
		// New pool records and draft saves must serialize even when the
		// domain does not have a system_settings row yet.
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = subpool.Read(ctx, tx, c.Domain, true); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		_, err = s.Change(ctx, "p", "owner", "save", Change{Project: "p", Draft: c})
		tx.Rollback()
		if err != ErrConflict {
			t.Fatalf("concurrent assignment returned %v", err)
		}
		put(e)
	}
	managed := c
	managed.PartnerDomain = false
	reject(managed)
	stale := e
	stale.VerifiedAt = time.Now().Add(-time.Hour)
	for _, change := range []func(*subpool.Entry){
		func(v *subpool.Entry) { v.Project = "other" },
		func(v *subpool.Entry) { v.Connection = "other" },
		func(v *subpool.Entry) { v.IP = "11.22.33.55" },
		func(v *subpool.Entry) { *v = stale },
	} {
		bad := e
		change(&bad)
		put(bad)
		reject(c)
	}
	put(e)
	exec("INSERT INTO franchise_services(id,project_id,revision,draft,live) VALUES('taken','other',1,'{}',$1)", Encode(c))
	reject(c)
	exec("UPDATE franchise_services SET live=NULL WHERE id='taken'")
	exec("INSERT INTO franchise_claims(resource,service) VALUES ($1,'taken')", "host:"+c.Domain)
	reject(c)
	exec("DELETE FROM franchise_services WHERE id='taken'")
	v, err := s.Change(ctx, "p", "owner", "save", Change{Project: "p", Draft: c})
	if err != nil {
		t.Fatal(err)
	}
	reject(c)
	put(stale)
	c.Name = "Edited"
	v, err = s.Change(ctx, "p", "owner", "save", Change{Project: "p", ID: v.ID, Revision: v.Revision, Draft: c})
	if err != nil {
		t.Fatal("unchanged domain blocked editing", err)
	}
	legacy := Record{Project: "p", ID: "legacy", Draft: Config{Domain: "legacy.example.org", PartnerDomain: true}}
	foreign := v
	foreign.ID, foreign.Project = "foreign", "other"
	info := PartnerDNS(ctx, s.DB, []Record{legacy, v, foreign})
	if info.IP != edge.IP || len(info.TXT) != 2 || info.TXT[v.ID] != e.TXT ||
		info.TXT[legacy.ID] != edge.txt(legacy.ID, legacy.Draft.Domain) {
		t.Fatal("incorrect pool or legacy challenge")
	}
	dns := edgeFixture{e.TXT, []netip.Addr{netip.MustParseAddr(edge.IP)}}
	proof, err := s.approvePartner(ctx, "p", v.ID, c, dns)
	if err != nil || proof != edge.proof(v.ID, c.Domain, c.External) {
		t.Fatal("wrong gateway proof", err)
	}
	exec("UPDATE franchise_services SET live=draft,published=revision WHERE id=$1", v.ID)
	renew := func(txt string, want bool) {
		t.Helper()
		dns.txt = txt
		s.renewPartners(ctx, dns)
		var extended bool
		if err := s.DB.QueryRowContext(ctx, "SELECT expires>now()+interval '50 minutes' FROM franchise_partner_domains WHERE service=$1", v.ID).Scan(&extended); err != nil || extended != want {
			t.Fatal("unexpected renewal", err)
		}
	}
	renew(edge.txt(v.ID, c.Domain), false)
	renew(e.TXT, true)
}

func testEdge(t *testing.T, s Service, id, host string) {
	t.Helper()
	cfg := edgeSettings{IP: "192.0.2.1", Key: strings.Repeat("x", 64)}
	f := t.TempDir() + "/edge.json"
	if err := os.WriteFile(f, Encode(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXOTTLE_FRANCHISE_EDGE", f)
	t.Setenv("AXOTTLE_FRANCHISE_ZONES", "")
	backend := httptest.NewServer(http.HandlerFunc(s.Store))
	defer backend.Close()
	registry := &edgeRegistry{store: backend.URL, key: cfg.Key}
	g := gate{edge: registry}
	ask := func(hostname, caller string, want int) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "http://"+caller+askPath+"?domain="+hostname, nil)
		g.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %d", hostname, w.Code)
		}
	}
	w := httptest.NewRecorder()
	s.Store(w, httptest.NewRequest("GET", edgePath, nil))
	if w.Code == 200 {
		t.Fatal("edge grants must stay private")
	}
	_, e := s.DB.Exec("INSERT INTO franchise_partner_domains VALUES ($1,$2,$3,now()+interval '10 minutes')", host, id, external)
	if e != nil {
		t.Fatal(e)
	}
	ask(host, "axottle-domain-gate:3011", 200)
	ask("unknown.example", "axottle-domain-gate:3011", 403)
	ask(host, host, 404)
	row := registry.table[host]
	if row.Live || row.Proof != cfg.proof(id, host, external) {
		t.Fatal("unpublished domain")
	}
	_, e = s.DB.Exec("UPDATE franchise_services SET live=live||'{\"PartnerDomain\":true}' WHERE id=$1", id)
	if e != nil {
		t.Fatal(e)
	}
	registry.attempt = time.Time{}
	registry.refresh(t.Context())
	if !registry.table[host].Live {
		t.Fatal("missing live grant")
	}
	row.Expires = time.Now().Unix() - 1
	registry.table[host] = row
	ask(host, "axottle-domain-gate:3011", 403)
	_, e = s.DB.Exec("UPDATE franchise_services SET live=live-'PartnerDomain' WHERE id=$1", id)
	if e != nil {
		t.Fatal(e)
	}
}
