package franchise

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/subpool"
)

func testGateways(t *testing.T) (edgeSettings, partnerGateway, string) {
	t.Helper()
	dir := t.TempDir()
	main := edgeSettings{IP: "11.22.33.44", Key: strings.Repeat("a", 48)}
	extra := partnerGateway{Project: "p", Connection: "rw", Node: "sub2", IP: "11.22.33.55", Key: strings.Repeat("b", 48)}
	for name, cfg := range map[string]any{"edge.json": main, "edges.json": []partnerGateway{extra}} {
		if err := os.WriteFile(dir+"/"+name, Encode(cfg), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AXOTTLE_FRANCHISE_EDGE", dir+"/edge.json")
	t.Setenv("AXOTTLE_FRANCHISE_EDGES", dir+"/edges.json")
	t.Setenv("AXOTTLE_FRANCHISE_ZONES", "")
	return main, extra, dir + "/edges.json"
}

func TestPartnerGatewayInventory(t *testing.T) {
	main, extra, path := testGateways(t)
	if got := PartnerGateways("p", "rw"); len(got) != 1 || got[extra.Node] != extra.IP ||
		len(PartnerGateways("other", "rw")) != 0 || len(PartnerGateways("p", "other")) != 0 {
		t.Fatal("gateway outside requested connection")
	}
	checkInvalid := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readPartnerGateways(main); err == nil {
			t.Fatal("accepted invalid inventory")
		}
		if r := coreRoutes(); len(r.byNode) != 0 || r.primary != main {
			t.Fatal("invalid extension affected default routing or was partially applied")
		}
	}
	for _, invalid := range []string{"null", "[] []", "{}", "[", strings.Repeat(" ", 65537)} {
		checkInvalid([]byte(invalid))
	}
	other := partnerGateway{"q", "other", "sub3", "11.22.33.66", strings.Repeat("c", 48)}
	for _, change := range []func(*partnerGateway){
		func(g *partnerGateway) { g.Project = "" },
		func(g *partnerGateway) { g.Connection = "with space" },
		func(g *partnerGateway) { g.Node = "gateway" },
		func(g *partnerGateway) { g.IP = "127.0.0.1" },
		func(g *partnerGateway) { g.IP = "10.0.0.1" },
		func(g *partnerGateway) { g.Key = "short" },
		func(g *partnerGateway) { g.Key += "\n" },
		func(g *partnerGateway) { g.Key = main.Key },
		func(g *partnerGateway) { g.IP = main.IP },
		func(g *partnerGateway) { g.Node = extra.Node },
		func(g *partnerGateway) { g.IP = extra.IP },
		func(g *partnerGateway) { g.Key = extra.Key },
	} {
		v := other
		change(&v)
		checkInvalid(Encode([]partnerGateway{extra, v}))
	}
	if err := os.WriteFile(path, Encode([]partnerGateway{extra, other}), 0600); err != nil {
		t.Fatal(err)
	}
	if r := coreRoutes(); len(r.byNode) != 2 {
		t.Fatal("valid gateways rejected")
	}
	if err := os.Chmod(path, 0640); err != nil {
		t.Fatal(err)
	}
	if _, err := readPartnerGateways(main); err == nil {
		t.Fatal("group-readable inventory")
	}
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXOTTLE_FRANCHISE_EDGES", path+".link")
	if _, err := readPartnerGateways(main); err == nil {
		t.Fatal("inventory symlink")
	}
	t.Setenv("AXOTTLE_FRANCHISE_EDGES", path+".missing")
	if r := coreRoutes(); r.primary != main || len(r.byNode) != 0 {
		t.Fatal("missing optional inventory")
	}
}

func TestPartnerGatewayScope(t *testing.T) {
	main, extra, _ := testGateways(t)
	routes := coreRoutes()
	h := partnerHost{"p", "rw", "shop", "sub.example.org"}
	entry := subpool.Entry{Project: h.project, Connection: h.connection, Node: extra.Node, Domain: h.domain, IP: extra.IP, TXT: "axottle=test"}
	cfg, ok := routes.resolveRecord(h, Encode(entry))
	if !ok || cfg.Key != extra.Key || h.txt(cfg, entry) != entry.TXT {
		t.Fatal("additional route not selected")
	}
	initial := entry
	initial.Initial = true
	if _, ok := routes.resolveRecord(h, Encode(initial)); ok {
		t.Fatal("primary SUB name cannot be a partner route")
	}
	if cfg, ok := routes.resolveRecord(h, nil); !ok || cfg != main {
		t.Fatal("legacy route")
	}
	for _, raw := range []string{"null", "{}", "[", "true"} {
		if _, ok := routes.resolveRecord(h, []byte(raw)); ok {
			t.Fatal("malformed route resolved to main")
		}
	}
	for _, change := range []func(*subpool.Entry){
		func(v *subpool.Entry) { v.Project = "q" },
		func(v *subpool.Entry) { v.Connection = "other" },
		func(v *subpool.Entry) { v.Node = "other" },
		func(v *subpool.Entry) { v.IP = main.IP },
		func(v *subpool.Entry) { v.IP = "11.22.33.66" },
		func(v *subpool.Entry) { v.Domain = "old.example.org" },
		func(v *subpool.Entry) { v.TXT = "" },
	} {
		bad := entry
		change(&bad)
		if _, ok := routes.resolveRecord(h, Encode(bad)); ok {
			t.Fatal("assignment outside gateway scope")
		}
	}
	info := DNSInfo{IP: main.IP, Targets: map[string]string{"ready": extra.IP, "pending": ""}}
	if info.Target("ready") != extra.IP || info.Target("legacy") != main.IP || info.Target("pending") != "" {
		t.Fatal("incorrect DNS fallback")
	}
	d := DeliveryDomain{ID: h.service, Domain: h.domain, Squad: external, Partner: true, GatewayIP: extra.IP,
		gatewayProject: h.project, gatewayConnection: h.connection, gatewayNode: entry.Node}
	old := domainClient
	t.Cleanup(func() { domainClient = old })
	signer := cfg
	calls := 0
	domainClient = func() *http.Client {
		return &http.Client{Transport: roundtrip(func(req *http.Request) (*http.Response, error) {
			calls++
			proof := signer.proof(h.service, h.domain, external)
			return response(sign(proof, []byte(req.Header.Get("X-Axottle-Nonce")+"/"+marker(h.domain, external))))
		})}
	}
	if !d.CheckGateway(t.Context()) {
		t.Fatal("additional gateway proof rejected")
	}
	plan := Transfer{Service: h.service, Squad: external, Published: 3, Target: entry, Until: time.Now().Unix() + 60}
	if !(Service{}).CheckTransfer(t.Context(), plan) {
		t.Fatal("new gateway did not prove the active squad")
	}
	signer = main
	if (Service{}).CheckTransfer(t.Context(), plan) {
		t.Fatal("the previous gateway cannot confirm the transfer")
	}
	plan.Until = time.Now().Unix() - 1
	if (Service{}).CheckTransfer(t.Context(), plan) || calls != 3 {
		t.Fatal("expired challenge")
	}
	if d.CheckGateway(t.Context()) {
		t.Fatal("proof from other gateway")
	}
	d.gatewayConnection = "other"
	if d.CheckGateway(t.Context()) || calls != 4 {
		t.Fatal("reassigned gateway challenge")
	}
}

func TestPartnerGatewaysWithoutDefault(t *testing.T) {
	_, extra, path := testGateways(t)
	t.Setenv("AXOTTLE_FRANCHISE_EDGE", path+".missing")
	routes := coreRoutes()
	h := partnerHost{"p", "rw", "shop", "sub.example.org"}
	entry := subpool.Entry{Project: h.project, Connection: h.connection, Node: extra.Node, Domain: h.domain, IP: extra.IP, TXT: "axottle=test"}
	cfg, ok := routes.resolve(h, entry)
	if !ok || cfg.Key != extra.Key || PartnerGateways("p", "rw")[extra.Node] != extra.IP {
		t.Fatal("explicit route requires a default gateway")
	}
	if _, ok := routes.resolve(h, subpool.Entry{}); ok {
		t.Fatal("unassigned legacy host inherited a scoped gateway")
	}
	if _, ok := routes.authenticate(""); ok {
		t.Fatal("empty default key accepted")
	}
	if err := os.WriteFile(path+".missing", []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if !coreRoutes().empty() {
		t.Fatal("invalid default silently ignored")
	}
}

type rotatingDNS struct {
	edgeFixture
	rotate func()
}

func (d rotatingDNS) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	d.rotate()
	return d.edgeFixture.LookupNetIP(ctx, network, host)
}

func TestPartnerGatewaysPostgres(t *testing.T) {
	s := paidJourneyService(t)
	ctx := t.Context()
	main, extra, path := testGateways(t)
	exec := func(q string, params ...any) {
		t.Helper()
		if _, err := s.DB.ExecContext(ctx, q, params...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE system_settings (LIKE public.system_settings INCLUDING ALL)")
	exec("INSERT INTO projects(id,name) VALUES ('p','Sandbox'),('q','Other')")
	s.Resolve = func(_ context.Context, _, c string) (string, string, string, error) {
		return c, deliveryTestBase, "fixture", nil
	}
	c := Config{Name: "Shop", Domain: "sub.example.org", PartnerDomain: true, Connection: "rw", External: external}
	e := subpool.Entry{Project: "p", Connection: c.Connection, Domain: c.Domain, Node: extra.Node,
		IP: extra.IP, TXT: "axottle=fixture", VerifiedAt: time.Now().Add(-time.Minute)}
	put := func(v subpool.Entry) {
		exec(`INSERT INTO system_settings(key,value_json) VALUES($1,$2)
 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json`, subpool.Key(v.Domain), Encode(v))
	}
	put(e)
	v, err := s.Change(ctx, "p", "owner", "save", Change{Project: "p", Draft: c})
	if err != nil {
		t.Fatal(err)
	}
	info := PartnerDNS(ctx, s.DB, []Record{v})
	if info.Target(v.ID) != extra.IP || info.IP != main.IP || info.TXT[v.ID] != e.TXT {
		t.Fatal("wrong draft address")
	}
	pending := e
	pending.Node = "unprepared"
	dns := edgeFixture{e.TXT, []netip.Addr{netip.MustParseAddr(extra.IP)}}
	if _, err := s.approvePartner(ctx, "p", v.ID, c, rotatingDNS{dns, func() { put(pending) }}); err != ErrConflict {
		t.Fatal("assignment changed during DNS", err)
	}
	info = PartnerDNS(ctx, s.DB, []Record{v})
	if info.Target(v.ID) != "" || info.TXT[v.ID] != "" {
		t.Fatal("unconfigured route inherited old gateway")
	}
	if _, err := s.approvePartner(ctx, "p", v.ID, c, dns); err == nil {
		t.Fatal("unconfigured draft received a lease")
	}
	put(e)
	list := func(key string, status int) map[string]edgeGrant {
		t.Helper()
		req := httptest.NewRequest("GET", edgePath, nil)
		req.Header.Set("X-Axottle-Edge", key)
		w := httptest.NewRecorder()
		s.edgeList(w, req)
		var grants map[string]edgeGrant
		if w.Code != status || status == 200 && json.Unmarshal(w.Body.Bytes(), &grants) != nil {
			t.Fatal("gateway response", w.Code)
		}
		return grants
	}
	list("wrong", 404)
	if len(list(extra.Key, 200)) != 0 || len(list(main.Key, 200)) != 0 {
		t.Fatal("unapproved grant")
	}
	proof, err := s.approvePartner(ctx, "p", v.ID, c, dns)
	if err != nil || proof != (edgeSettings{IP: extra.IP, Key: extra.Key}).proof(v.ID, c.Domain, c.External) {
		t.Fatal("wrong additional proof", err)
	}
	if grants := list(extra.Key, 200); len(grants) != 1 || grants[c.Domain].Live || grants[c.Domain].Proof != proof || len(list(main.Key, 200)) != 0 {
		t.Fatal("draft grant misrouted")
	}
	exec("UPDATE franchise_services SET draft=draft-'PartnerDomain' WHERE id=$1", v.ID)
	if grant := list(extra.Key, 200)[c.Domain]; grant.Live || grant.Proof != proof || len(list(main.Key, 200)) != 0 {
		t.Fatal("managed draft did not receive a challenge on the assigned gateway")
	}
	exec(`UPDATE franchise_services SET draft=draft||'{"PartnerDomain":true}'::jsonb WHERE id=$1`, v.ID)
	exec("UPDATE franchise_services SET live=draft,published=revision WHERE id=$1", v.ID)
	exec("INSERT INTO franchise_claims(resource,service) VALUES ($1,$3),($2,$3)", "host:"+c.Domain, "external:"+external, v.ID)
	legacy := c
	legacy.Domain = "legacy.example.org"
	exec("INSERT INTO franchise_services(id, project_id, revision, draft, live, published) VALUES ('legacy','q',1,'{}',$1,1)", Encode(legacy))
	exec("INSERT INTO franchise_partner_domains VALUES ($1,'legacy',$2,now()+interval '10 minutes')", legacy.Domain, external)
	mainGrants, otherGrants := list(main.Key, 200), list(extra.Key, 200)
	if len(mainGrants) != 1 || !mainGrants[legacy.Domain].Live || len(otherGrants) != 1 || !otherGrants[c.Domain].Live {
		t.Fatal("published grant outside gateway")
	}
	domains, err := s.DeliveryDomains(ctx, "p", "rw", v.ID)
	if err != nil || len(domains) != 1 || domains[0].GatewayIP != extra.IP || strings.Contains(string(Encode(domains)), extra.IP) {
		t.Fatal("wrong public route", err)
	}
	exec("UPDATE franchise_services SET project_id='q' WHERE id=$1", v.ID)
	if len(list(extra.Key, 200)) != 0 || len(list(main.Key, 200)) != 1 {
		t.Fatal("foreign project received grant")
	}
	exec("UPDATE franchise_services SET project_id='p' WHERE id=$1", v.ID)
	t.Setenv("AXOTTLE_FRANCHISE_EDGE", path+".missing")
	list(main.Key, 404)
	if grants := list(extra.Key, 200); len(grants) != 1 || !grants[c.Domain].Live {
		t.Fatal("default-free installation leaked a legacy host or lost its own route")
	}
	info = PartnerDNS(ctx, s.DB, []Record{v, {ID: "legacy", Project: "q", Draft: legacy}})
	if info.IP != "" || info.Target(v.ID) != extra.IP || info.TXT[v.ID] != e.TXT ||
		info.Target("legacy") != "" || info.TXT["legacy"] != "" {
		t.Fatal("inferred address without a configured default")
	}
	domains, err = s.DeliveryDomains(ctx, "p", "rw", v.ID)
	if err != nil || len(domains) != 1 || domains[0].GatewayIP != extra.IP {
		t.Fatal("lost published gateway in default-free installation", err)
	}
	e.VerifiedAt = time.Now().Add(-time.Hour)
	put(e)
	renew := func(resolver dnsResolver, want bool) {
		t.Helper()
		s.renewPartners(ctx, resolver)
		var renewed bool
		if err = s.DB.QueryRowContext(ctx, "SELECT expires>now()+interval '50 minutes' FROM franchise_partner_domains WHERE service=$1", v.ID).Scan(&renewed); err != nil || renewed != want {
			t.Fatal("unexpected renewal decision", err)
		}
	}
	renew(rotatingDNS{dns, func() { put(pending) }}, false)
	put(e)
	// A transferred zone keeps its original publication and is renewed
	// by the assigned gateway only while both live claims remain intact.
	exec("UPDATE franchise_services SET live=live-'PartnerDomain' WHERE id=$1", v.ID)
	if err := os.WriteFile(path+".zones", Encode([]zone{{Project: "p", Connection: "rw", Suffix: "example.org", Control: "zone.example.org"}}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXOTTLE_FRANCHISE_ZONES", path+".zones")
	renew(dns, true)
	exec("UPDATE franchise_partner_domains SET expires=now()+interval '20 minutes' WHERE service=$1", v.ID)
	t.Setenv("AXOTTLE_FRANCHISE_EDGES", path+".missing")
	domains, err = s.DeliveryDomains(ctx, "p", "rw", v.ID)
	if err != nil || len(domains) != 1 || !domains[0].UsesGateway() || s.CheckGateway(ctx, domains[0]) {
		t.Fatal("lost gateway accepted unsigned proof", err)
	}
	t.Setenv("AXOTTLE_FRANCHISE_EDGES", path)
	exec("DELETE FROM franchise_claims WHERE service=$1 AND resource=$2", v.ID, "external:"+external)
	renew(dns, false)
	if granted := list(extra.Key, 200)[c.Domain]; granted.Live {
		t.Fatal("revoked squad still has a live route")
	}
}
