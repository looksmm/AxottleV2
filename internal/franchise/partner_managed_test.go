package franchise

import (
	"context"
	"database/sql"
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

func TestManagedPartnerGatewaysPostgres(t *testing.T) {
	s := paidJourneyService(t)
	ctx := t.Context()
	main, file, path := testGateways(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := s.DB.ExecContext(ctx, q, args...)
		must(err)
	}
	begin := func() *sql.Tx {
		t.Helper()
		tx, err := s.DB.BeginTx(ctx, nil)
		must(err)
		t.Cleanup(func() { _ = tx.Rollback() })
		return tx
	}
	exec(`CREATE TABLE system_settings (LIKE public.system_settings INCLUDING ALL);
 CREATE TABLE nodes (LIKE public.nodes INCLUDING ALL);
 CREATE TABLE agents (LIKE public.agents INCLUDING ALL);
 CREATE TABLE remnawave_connections (LIKE public.remnawave_connections INCLUDING ALL);
 INSERT INTO projects(id,name) VALUES ('p','Sandbox');
 INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted) VALUES ('rw','p','Test','https://panel.example.org/api/','fixture');
 INSERT INTO nodes(id,project_id,name,ip,status,node_type,runtime_mode,management_mode,connection_id)
 VALUES ('n','p','SUB','11.22.33.66','active','subscription','subscription_page','axottle_managed','rw');
 INSERT INTO agents(id,node_id,auth_token_hash,status,enrolled_at) VALUES ('a','n','test','online',to_timestamp(1000))`)
	g := subpool.ManagedGateway{Project: "p", Connection: "rw", Node: "n", IP: "11.22.33.66", Agent: "a", Enrollment: "1000.000000"}
	e := subpool.Entry{Project: g.Project, Connection: g.Connection, Node: g.Node, IP: g.IP, Domain: "sub.example.org", TXT: "axottle=fixture", VerifiedAt: time.Now().Add(-time.Minute)}
	exec("INSERT INTO system_settings(key,value_json) VALUES ($1,$2)", subpool.Key(e.Domain), Encode(e))
	tx := begin()
	g, err := subpool.PrepareGateway(ctx, tx, s.Vault, g)
	must(err)
	must(tx.Commit())
	list := func(key string, status int) map[string]edgeGrant {
		t.Helper()
		req := httptest.NewRequest("GET", edgePath, nil)
		req.Header.Set("X-Axottle-Edge", key)
		w := httptest.NewRecorder()
		s.edgeList(w, req)
		var grants map[string]edgeGrant
		if w.Code != status || status == 200 && (json.Unmarshal(w.Body.Bytes(), &grants) != nil || grants == nil) ||
			strings.Contains(w.Body.String(), g.Key) {
			t.Fatal("invalid gateway reply", w.Code)
		}
		return grants
	}
	inventory := func(tx *sql.Tx, active bool) {
		t.Helper()
		m, err := ManagedPartnerGateways(ctx, tx, "p", "rw", s.Vault)
		must(err)
		if m[file.Node] != file.IP || (m[g.Node] == g.IP) != active {
			t.Fatal("incorrect gateway inventory")
		}
		for _, scope := range [][2]string{{"other", "rw"}, {"p", "other"}} {
			m, err = ManagedPartnerGateways(ctx, tx, scope[0], scope[1], s.Vault)
			if err != nil || len(m) != 0 {
				t.Fatal("cross-scope registration", err)
			}
		}
	}
	config := Config{Name: "Example", Domain: e.Domain, Connection: "rw", PartnerDomain: true, External: external}
	draft := Record{ID: "shop", Project: "p", Draft: config}
	dns := edgeFixture{e.TXT, []netip.Addr{netip.MustParseAddr(g.IP)}}
	checkDNS := func(active bool) {
		t.Helper()
		d := PartnerDNS(ctx, s.DB, []Record{draft}, s.Vault)
		if d.IP != main.IP || active && (d.Target(draft.ID) != g.IP || d.TXT[draft.ID] != e.TXT) ||
			!active && (d.Target(draft.ID) != "" || d.TXT[draft.ID] != "") || strings.Contains(string(Encode(d)), g.Key) {
			t.Fatal("incorrect DNS exposure")
		}
	}
	tx = begin()
	inventory(tx, false)
	checkDNS(false)
	if _, err := s.approvePartner(ctx, "p", draft.ID, config, dns); err == nil {
		t.Fatal("pending gateway received a lease")
	}
	must(subpool.ActivateGateway(ctx, tx, s.Vault, g))
	inventory(tx, true)
	// The separate connection still sees only the pending health response.
	if len(list(g.Key, 200)) != 0 {
		t.Fatal("uncommitted registration exposed grants")
	}
	must(tx.Commit())
	checkDNS(true)
	s.Resolve = func(_ context.Context, _, c string) (string, string, string, error) {
		return c, deliveryTestBase, "fixture", nil
	}
	draft, err = s.Change(ctx, "p", "owner", "save", Change{Project: "p", Draft: config})
	must(err)
	proof, err := s.approvePartner(ctx, "p", draft.ID, config, dns)
	must(err)
	if list(g.Key, 200)[e.Domain].Proof != proof || len(list(main.Key, 200))+len(list(file.Key, 200)) != 0 {
		t.Fatal("grant served by wrong gateway")
	}
	exec("UPDATE franchise_services SET live=draft,published=revision WHERE id=$1", draft.ID)
	exec("INSERT INTO franchise_claims(resource,service) VALUES ($1,$3),($2,$3)", "host:"+config.Domain, "external:"+external, draft.ID)
	domains, err := s.DeliveryDomains(ctx, "p", "rw", draft.ID)
	if err != nil || len(domains) != 1 || domains[0].GatewayIP != g.IP || strings.Contains(string(Encode(domains)), g.Key) {
		t.Fatal("incorrect delivery challenge", err)
	}
	d := domains[0]
	old := domainClient
	t.Cleanup(func() { domainClient = old })
	calls := 0
	domainClient = func() *http.Client {
		return &http.Client{Transport: roundtrip(func(req *http.Request) (*http.Response, error) {
			calls++
			return response(sign(proof, []byte(req.Header.Get("X-Axottle-Nonce")+"/"+marker(d.Domain, d.Squad))))
		})}
	}
	tx = begin()
	if !LockDeliveryDomain(ctx, tx, "p", "rw", d, s.Vault) || !s.CheckGateway(ctx, d) || !list(g.Key, 200)[d.Domain].Live {
		t.Fatal("live gateway unavailable")
	}
	must(tx.Commit())
	longLease := func() bool {
		t.Helper()
		var ok bool
		must(s.DB.QueryRowContext(ctx, "SELECT expires>now()+interval '45 minutes' FROM franchise_partner_domains WHERE host=$1", d.Domain).Scan(&ok))
		return ok
	}
	s.renewPartners(ctx, dns)
	if !longLease() {
		t.Fatal("matching lease was not renewed")
	}
	exec("UPDATE franchise_partner_domains SET expires=now()+interval '10 minutes'")
	s.renewPartners(ctx, rotatingDNS{dns, func() { exec("UPDATE agents SET enrolled_at=to_timestamp(2000)") }})
	if longLease() {
		t.Fatal("lease renewed after re-enrollment")
	}
	checkDNS(false)
	list(g.Key, 404)
	tx = begin()
	inventory(tx, false)
	if LockDeliveryDomain(ctx, tx, "p", "rw", d, s.Vault) || s.CheckGateway(ctx, d) || calls != 1 {
		t.Fatal("stale registration accepted")
	}
	must(tx.Rollback())
	exec("UPDATE agents SET enrolled_at=to_timestamp(1000); UPDATE nodes SET ip='11.22.33.77'")
	list(g.Key, 404)
	checkDNS(false)
	exec("UPDATE nodes SET ip='11.22.33.66',management_mode='agentless'")
	list(g.Key, 404)
	exec("UPDATE nodes SET management_mode='axottle_managed'; UPDATE agents SET id='other'")
	list(g.Key, 404)
	exec("UPDATE agents SET id='a'; UPDATE remnawave_connections SET project_id='other'")
	list(g.Key, 404)
	exec("UPDATE remnawave_connections SET project_id='p'")
	file.IP = g.IP
	must(os.WriteFile(path, Encode([]partnerGateway{file}), 0600))
	tx = begin()
	if _, err := ManagedPartnerGateways(ctx, tx, "p", "rw", s.Vault); err != ErrConflict {
		t.Fatal("legacy conflict accepted")
	}
	must(tx.Rollback())
	exec("UPDATE agents SET enrolled_at=to_timestamp(3000)")
	tx = begin()
	if gateways, err := ManagedPartnerGateways(ctx, tx, "p", "rw", s.Vault); err != nil || gateways[file.Node] != file.IP {
		t.Fatal("retired owner disabled file route", err)
	}
	must(tx.Rollback())
	list(g.Key, 404)
}
