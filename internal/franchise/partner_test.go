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
	if e := cfg.verify(t.Context(), c, "one", host); e != nil {
		t.Fatal(e)
	}
	if cfg.verify(t.Context(), c, "two", host) == nil {
		t.Fatal("cross-service proof")
	}
	c.ips = append(c.ips, netip.MustParseAddr("2001:db8::1"))
	if cfg.verify(t.Context(), c, "one", host) == nil {
		t.Fatal("mixed origins")
	}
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
