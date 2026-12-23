package nativeengine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2-engine/runtime/subpool"
	"github.com/looksmm/AxottleV2/internal/franchise"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

type poolFixtureDNS struct {
	txt string
	ips []netip.Addr
}

func (f poolFixtureDNS) LookupTXT(context.Context, string) ([]string, error) {
	return []string{f.txt}, nil
}
func (f poolFixtureDNS) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return f.ips, nil
}
func TestPoolDNS(t *testing.T) {
	d := poolDomain{Domain: "test.example.net", IP: "11.22.33.44", TXT: "axottle=fixture", Node: "n", Kind: "free"}
	addr := netip.MustParseAddr(d.IP)
	var calls int
	probe := func(_ context.Context, ip, host string) bool { calls++; return ip == d.IP && host == d.Domain }
	for _, bad := range []poolFixtureDNS{{"wrong", []netip.Addr{addr}}, {d.TXT, nil}, {d.TXT, []netip.Addr{addr, netip.MustParseAddr("::1")}}} {
		if e := checkPoolDomain(t.Context(), d, bad, probe); !e.VerifiedAt.IsZero() || calls != 0 {
			t.Fatal("unconfirmed host")
		}
	}
	e := checkPoolDomain(t.Context(), d, poolFixtureDNS{d.TXT, []netip.Addr{addr}}, probe)
	if !e.Ready() || !e.HTTPS || calls != 1 {
		t.Fatal("verified endpoint lost")
	}
}

func TestPoolServices(t *testing.T) {
	now := time.Now()
	n := poolNode{ID: "n", Domain: "sub.example.org", IP: "11.22.33.44"}
	if s := n.serviceStatus(n.IP); s.Agent != "unknown" || s.Gateway != "unknown" || s.HeartbeatAt != nil {
		t.Fatal("address is not service health", s)
	}
	n.heartbeat = &now
	if s := n.serviceStatus(""); s.Agent != "offline" || s.Gateway != "unknown" || !s.HeartbeatAt.Equal(now) {
		t.Fatal(s)
	}
	n.Online, n.Ready = true, true
	cfg := &subpage.Server{Origin: "11.22.33.66", Prefix: "sub"}
	healthy := subpage.TargetState{Domain: n.Domain, Target: n.IP, Origin: cfg.Origin, Prefix: cfg.Prefix,
		Installed: true, Synced: true, Pages: 1, HTTPS: true, Days: 3}
	for _, tc := range []struct {
		name                 string
		configured, setup    bool
		change               func(*subpage.TargetState)
		checked, page, caddy bool
	}{
		{"main", true, false, nil, true, true, true},
		{"setup", false, true, nil, true, true, true},
		{"removed main", false, false, nil, false, false, false},
		{"changed origin", true, false, func(s *subpage.TargetState) { s.Origin = "11.22.33.77" }, false, false, false},
		{"different domain", false, true, func(s *subpage.TargetState) { s.Domain = "old.example.org" }, false, false, false},
		{"different IP", false, true, func(s *subpage.TargetState) { s.Target = "11.22.33.45" }, false, false, false},
		{"busy", false, true, func(s *subpage.TargetState) { s.Problem = "busy" }, false, false, false},
		{"installing", false, true, func(s *subpage.TargetState) { s.Installation = "running" }, false, false, false},
		{"not installed", false, true, func(s *subpage.TargetState) { s.Installed = false }, true, false, false},
		{"empty snapshot", false, true, func(s *subpage.TargetState) { s.Pages = 0 }, true, false, true},
		{"sync pending", false, true, func(s *subpage.TargetState) { s.Synced = false }, true, false, true},
		{"no HTTPS", false, true, func(s *subpage.TargetState) { s.HTTPS = false }, true, true, false},
		{"expired certificate", false, true, func(s *subpage.TargetState) { s.Days = 0 }, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, state := n, healthy
			node.Configured = tc.configured
			if tc.change != nil {
				tc.change(&state)
			}
			raw, _ := json.Marshal(state)
			node.Services = node.serviceStatus("11.22.33.55")
			node.observeServices(cfg, tc.setup, now, raw)
			s := node.Services
			if s.Agent != "online" || s.Gateway != "separate" || (s.CheckedAt != nil) != tc.checked ||
				(s.Subpage == "running") != tc.page || (s.Caddy == "running") != tc.caddy {
				t.Fatal(s)
			}
		})
	}
}

func TestDeliveryPoolPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("admins admin_projects admin_totp sessions remnawave_connections secrets franchise_services franchise_claims node_domains subscription_page_instances decoy_site_deployments flow_blocks") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(`CREATE TABLE franchise_partner_domains(host text PRIMARY KEY,service text,squad text,expires timestamptz NOT NULL)`)
	exec(fmt.Sprintf(`INSERT INTO admins(id,username,permissions,is_bootstrap_superuser) VALUES ('me','owner','["*"]',true),('b','staff','["*"]',false);
 INSERT INTO sessions(id,admin_id,token_hash,expires_at) VALUES('s1','me','%x',now()+interval '1 hour'),('s2','b','%x',now()+interval '1 hour');
 INSERT INTO admin_projects(admin_id,project_id) VALUES('me','p'),('b','p');
 INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted) VALUES ('rw','p','Live','https://panel.example.org/api/','other');
 UPDATE nodes SET ip='11.22.33.44',domain='',node_type='subscription',runtime_mode='subscription_page', connection_id='rw' WHERE id='n';
 UPDATE agents SET capabilities_json='{"subscription_delivery":true}' WHERE id='a'`, sha256.Sum256([]byte("owner")), sha256.Sum256([]byte("staff"))))
	t.Setenv("AXOTTLE_SUBSCRIPTION_SERVER", "")
	api := NewAPIPlane(db, NewAgentPlane(db, nil))
	var err error
	api.Secrets, err = secretstore.New(db, strings.Repeat("x", 36))
	if err != nil {
		t.Fatal(err)
	}
	api.delivery.partnerDNS = func([]franchise.Record) franchise.DNSInfo { return franchise.DNSInfo{IP: "11.22.33.55"} }
	request := func(user string, q *poolRequest, status int) poolView {
		t.Helper()
		method, body := "GET", ""
		if q != nil {
			method = "POST"
			data, _ := json.Marshal(q)
			body = string(data)
		}
		req := httptest.NewRequest(method, "/api/v1/subscription-page/server?connection_id=rw&view=pool", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+user)
		req.Header.Set("X-Axottle-Project", "p")
		out := httptest.NewRecorder()
		var got poolView
		if !api.Handle(out, req) || out.Code != status || json.Unmarshal(out.Body.Bytes(), &got) != nil {
			t.Fatalf("%s got %d want %d %s", method, out.Code, status, out.Body.String())
		}
		return got
	}
	get := func() poolView { t.Helper(); return request("owner", nil, 200) }
	request("staff", nil, 403)
	p := get()
	if !p.node("n").Ready || len(p.Domains) != 0 || len(p.Revision) != 64 {
		t.Fatal(p)
	}
	if s := p.node("n").Services; s == nil || s.Agent != "online" || s.HeartbeatAt == nil || s.CheckedAt != nil ||
		s.Subpage != "unknown" || s.Caddy != "unknown" || s.Gateway != "separate" {
		t.Fatal("prepared node without a domain", s)
	}
	t.Run("managed zone is visible but cannot be taken over", func(t *testing.T) {
		const name = "test1.example.org"
		exec(`INSERT INTO franchise_services(id,project_id,revision,draft) VALUES('zone','p',3,'{"Name":"Shop","Connection":"rw","Domain":"test1.example.org"}');
 UPDATE franchise_services SET live=draft,published=revision WHERE id='zone';
 INSERT INTO franchise_claims(resource,service) VALUES ('host:test1.example.org','zone')`)
		view := get()
		existing := view.domain(name)
		if existing.Kind != "legacy" || existing.Franchise != "zone" || existing.Name != "Shop" || existing.TXT != "" || existing.IP != "" || existing.Remove || existing.Move || existing.MoveBlocked != "squad" {
			t.Fatal(existing)
		}
		for _, action := range []string{"add", "remove", "move", "check", "gateway", "primary"} {
			request("owner", &poolRequest{action, "n", name, view.Revision}, 409)
		}
		exec(`DELETE FROM franchise_claims WHERE service='zone';DELETE FROM franchise_services WHERE id='zone'`)
	})
	t.Run("a managed unpublished address keeps its draft and both claims", func(t *testing.T) {
		const host = "draft.managed.example.org"
		const squad = "00000000-1111-2222-3333-444444444444"
		zones := t.TempDir() + "/zones"
		setZone := func(connection string) {
			t.Helper()
			if err := os.WriteFile(zones, []byte(`[{"Suffix":"managed.example.org","Control":"zone.example.org","Project":"p","Connection":"`+connection+`"}]`), 0600); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("AXOTTLE_FRANCHISE_ZONES", zones)
		setZone("another")
		exec(`UPDATE nodes SET domain='main.example.org' WHERE id='n';
 INSERT INTO franchise_services(id,project_id,revision,draft) VALUES('shop','p',3,'{"Name":"Shop","Connection":"rw","Domain":"` + host + `","External":"` + squad + `"}')`)
		defer exec(`DELETE FROM system_settings WHERE key LIKE '%.` + host + `';DELETE FROM franchise_partner_domains;DELETE FROM franchise_claims WHERE service='shop';DELETE FROM franchise_services WHERE id='shop';UPDATE nodes SET domain='' WHERE id='n'`)
		if d := get().domain(host); d.Move || d.MoveBlocked != "zone" {
			t.Fatal(d)
		}
		setZone("rw")
		free := get()
		if d := free.domain(host); d.Kind != "draft" || !d.Move || d.IP != "" || d.Node != "" || d.TXT != "" {
			t.Fatal(d)
		}
		exec("INSERT INTO franchise_claims(resource,service) VALUES ('host:" + host + "','shop')")
		request("owner", &poolRequest{"move", "n", host, free.Revision}, 409)
		if get().domain(host).Move {
			t.Fatal("partial binding")
		}
		exec("INSERT INTO franchise_claims(resource,service) VALUES ('external:" + squad + "','shop')")
		request("owner", &poolRequest{"move", "n", host, get().Revision}, 200)
		if d := get().domain(host); d.Node != "n" || d.State != "gateway" || !d.Move || d.Remove {
			t.Fatal(d)
		}
		tx, err := db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		job := gatewayJob{Domain: host, Draft: "shop", Revision: 3, ManagedDraft: true}
		entry, err := job.reservation(t.Context(), tx, "p", "rw")
		tx.Rollback()
		if err != nil || entry.Node != "n" || entry.Initial {
			t.Fatal(entry, err)
		}
		request("owner", &poolRequest{"move", "gateway", host, get().Revision}, 200)
		if d := get().domain(host); d.Node != "gateway" || d.TXT == "" || d.TXT == entry.TXT || d.Kind != "draft" {
			t.Fatal(d)
		}
		exec("INSERT INTO franchise_partner_domains VALUES('" + host + "','shop','" + squad + "',now()+interval '10 minutes')")
		request("owner", &poolRequest{"move", "n", host, get().Revision}, 409)
		var ok bool
		if err := db.QueryRow(`SELECT revision=3 AND live IS NULL AND NOT(draft ? 'PartnerDomain') AND
 (SELECT count(*) FROM franchise_claims WHERE service='shop')=2 FROM franchise_services WHERE id='shop'`).Scan(&ok); err != nil || !ok {
			t.Fatal("draft or ownership changed", err)
		}
	})
	t.Run("transfer a published managed host without changing the owner or the old assignment", func(t *testing.T) {
		const name = "test1.managed.example.org"
		const squad = "00000000-1111-2222-3333-444444444444"
		const key = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		dir := t.TempDir()
		for file, contents := range map[string]string{
			"zones": `[{"Suffix":"managed.example.org","Control":"zone.example.org","Project":"p","Connection":"rw"}]`,
			"edges": `[{"Project":"p","Connection":"rw","Node":"n","IP":"11.22.33.44","Key":"` + key + `"}]`,
		} {
			if err := os.WriteFile(dir+"/"+file, []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("AXOTTLE_FRANCHISE_ZONES", dir+"/zones")
		t.Setenv("AXOTTLE_FRANCHISE_EDGES", dir+"/edges")
		t.Setenv("AXOTTLE_FRANCHISE_EDGE", dir+"/missing")
		exec(`UPDATE nodes SET domain='main.example.org' WHERE id='n';
 INSERT INTO franchise_services(id,project_id,revision,draft) VALUES('zone','p',3,'{"Name":"Shop","Connection":"rw","Domain":"` + name + `","External":"` + squad + `"}');
 UPDATE franchise_services SET live=draft,published=revision WHERE id='zone';
 INSERT INTO franchise_claims(resource,service) VALUES ('host:` + name + `','zone'),('external:` + squad + `','zone')`)
		defer exec(`DELETE FROM system_settings WHERE key LIKE '%.` + name + `';DELETE FROM franchise_partner_domains;DELETE FROM franchise_claims WHERE service='zone';DELETE FROM franchise_services WHERE id='zone';UPDATE nodes SET domain='' WHERE id='n'`)
		type grant struct {
			Live            bool
			External, Proof string
		}
		getGrant := func() map[string]grant {
			t.Helper()
			r := httptest.NewRequest("GET", "/franchise-store/domains", nil)
			r.Header.Set("X-Axottle-Edge", key)
			w := httptest.NewRecorder()
			api.franchises().Store(w, r)
			var grants map[string]grant
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &grants) != nil {
				t.Fatal(w.Code, w.Body.String())
			}
			return grants
		}
		// Editing the bot after publication must not publish the new draft or
		// prevent assigning the live name to the only SUB on this connection.
		exec(`UPDATE franchise_services SET draft=draft||'{"Name":"Pending"}'::jsonb,revision=5 WHERE id='zone'`)
		move := poolRequest{"move", "n", name, get().Revision}
		if d := get().domain(name); d.Kind != "legacy" || !d.Move || d.Remove {
			t.Fatal(d)
		}
		request("staff", &move, 403)
		exec("INSERT INTO node_domains(id,node_id,domain) VALUES ('occupied','n','" + name + "')")
		if get().domain(name).Move {
			t.Fatal("address also assigned to a node")
		}
		request("owner", &move, 409)
		exec("DELETE FROM node_domains WHERE id='occupied'")
		exec("UPDATE franchise_services SET published=4,revision=6 WHERE id='zone'")
		request("owner", &move, 409)
		t.Setenv("AXOTTLE_FRANCHISE_EDGES", dir+"/unconfigured")
		exec(`INSERT INTO system_settings(key,value_json) VALUES('delivery.sub.v1.fixture','{"node":"n"}');
 UPDATE agents SET capabilities_json=capabilities_json||'{"subscription_gateway":true,"subscription_gateway_update":true}'::jsonb WHERE id='a'`)
		move.Revision = get().Revision
		request("owner", &move, 200)
		if d := get().domain(name); d.GatewayAction != subpool.GatewayInstall || d.TXT != "" {
			t.Fatal("first transfer cannot prepare gateway", d)
		}
		t.Setenv("AXOTTLE_FRANCHISE_EDGES", dir+"/edges")
		exec(`DELETE FROM system_settings WHERE key='delivery.sub.v1.fixture';
 UPDATE agents SET capabilities_json=capabilities_json-'subscription_gateway' WHERE id='a'`)
		staged := get().domain(name)
		if !staged.Transferring || staged.TXT == "" || staged.Node != "n" || len(getGrant()) != 0 {
			t.Fatal(staged)
		}
		request("owner", &poolRequest{"cancel_transfer", "n", name, get().Revision}, 200)
		if get().domain(name).Transferring {
			t.Fatal("cancel failed")
		}
		move.Revision = get().Revision
		request("owner", &move, 200)
		d := get().domain(name)
		if d.TXT == staged.TXT {
			t.Fatal("stale authorization")
		}
		observe := func(action string, https bool) {
			t.Helper()
			now := time.Now().UTC()
			e := subpool.Entry{Domain: name, Node: "n", IP: d.IP, TXT: d.TXT, CheckedAt: now, VerifiedAt: now, HTTPS: https}
			if err := api.writePool(t.Context(), "p", "rw", poolRequest{action, "n", name, get().Revision}, e); err != nil {
				t.Fatal(err)
			}
		}
		observe("verify_txt", false)
		if g := getGrant()[name]; g.Live || g.External != squad || len(g.Proof) != 64 {
			t.Fatal("expected only a challenge", g)
		}
		observe("activate", false)
		if e, err := subpool.Read(t.Context(), db, name, false); err != nil || e.Domain != "" || !get().domain(name).Transferring {
			t.Fatal("failed HTTPS replaced active route", err)
		}
		observe("activate", true)
		active := get()
		if v := active.domain(name); v.Transferring || v.Kind != "partner" || v.State != "ready" || v.Franchise != "zone" || !getGrant()[name].Live || active.node("n").Domain != "main.example.org" {
			t.Fatal(v)
		}
		var intact bool
		if err := db.QueryRow("SELECT published=4 AND revision=6 AND live->>'Name'='Shop' AND draft->>'Name'='Pending' AND NOT (live ? 'PartnerDomain') FROM franchise_services WHERE id='zone'").Scan(&intact); err != nil || !intact {
			t.Fatal("publication modified", err)
		}
		request("owner", &poolRequest{"move", "gateway", name, active.Revision}, 200)
		if !getGrant()[name].Live || get().domain(name).PreviousIP != d.IP {
			t.Fatal("staging a second move interrupted delivery")
		}
	})
	t.Run("existing node alias and managed suffix", func(t *testing.T) {
		exec(`INSERT INTO node_domains(id,node_id,domain) VALUES ('existing','n','alias.example.org')`)
		request("owner", &poolRequest{"add", "n", "alias.example.org", get().Revision}, 409)
		if get().node("n").Domain != "" {
			t.Fatal("took ownership of existing alias")
		}
		exec("DELETE FROM node_domains WHERE id='existing'")
		f := t.TempDir() + "/zones.json"
		if err := os.WriteFile(f, []byte(`[{"Suffix":"managed.example.org","Project":"p","Connection":"rw"}]`), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AXOTTLE_FRANCHISE_ZONES", f)
		request("owner", &poolRequest{"add", "n", "primary.managed.example.org", get().Revision}, 200)
		v := get()
		if len(v.ManagedZones) != 1 || v.ManagedZones[0] != "managed.example.org" {
			t.Fatal(v.ManagedZones)
		}
		request("owner", &poolRequest{"add", "n", "extra.managed.example.org", v.Revision}, 409)
		request("owner", &poolRequest{"add", "n", "extra.example.org", v.Revision}, 200)
		v = get()
		if d := v.domain("extra.example.org"); d.GatewayAction != "primary_required" || !d.Remove {
			t.Fatal(d)
		}
		request("owner", &poolRequest{"gateway", "n", "extra.example.org", v.Revision}, 409)
		request("owner", &poolRequest{"remove", "n", "extra.example.org", v.Revision}, 200)
		request("owner", &poolRequest{"remove", "n", "primary.managed.example.org", get().Revision}, 200)
	})
	t.Run("add before DNS and remove only the same unused reservation", func(t *testing.T) {
		const name = "unused.example.org"
		for _, node := range []string{"n", "gateway"} {
			request("owner", &poolRequest{"add", node, name, get().Revision}, 200)
			view := get()
			first := view.domain(name)
			if first.State != "dns" || first.Checked != nil || !first.Remove || first.TXT == "" {
				t.Fatal(first)
			}
			remove := poolRequest{"remove", node, name, view.Revision}
			request("staff", &remove, 403)
			request("owner", &poolRequest{"remove", "other", name, view.Revision}, 409)
			exec(`INSERT INTO franchise_partner_domains(host,expires) VALUES ('unused.example.org',now()+interval '1 minute')`)
			request("owner", &remove, 409)
			if get().domain(name).Remove {
				t.Fatal("live TLS grant not protected")
			}
			exec(`DELETE FROM franchise_partner_domains WHERE host='unused.example.org'`)
			request("owner", &remove, 200)
			if v := get(); v.domain(name).Domain != "" || v.node("n").Domain != "" {
				t.Fatal("not released", v)
			}
			request("owner", &poolRequest{"add", node, name, get().Revision}, 200)
			request("owner", &remove, 409)
			view = get()
			if view.domain(name).TXT == first.TXT {
				t.Fatal("reused old DNS proof")
			}
			remove.Revision = view.Revision
			request("owner", &remove, 200)
		}
	})
	p = get()
	req := poolRequest{"add", "gateway", "partner.example.org", p.Revision}
	request("staff", &req, 403)
	request("owner", &req, 200)
	request("owner", &req, 409)
	p = get()
	d := p.domain(req.Domain)
	if d.TXT == "" || d.Partner || d.State != "dns" || p.node("n").Domain != "" {
		t.Fatal(p)
	}
	check := func(d poolDomain, https bool) {
		t.Helper()
		req := poolRequest{"check", d.Node, d.Domain, get().Revision}
		e := subpool.Entry{Domain: d.Domain, IP: d.IP, Node: d.Node, TXT: d.TXT, CheckedAt: time.Now(), VerifiedAt: time.Now(), HTTPS: https}
		if err := api.writePool(t.Context(), "p", "rw", req, e); err != nil {
			t.Fatal(err)
		}
	}
	check(d, false)
	p = get()
	if !p.domain(req.Domain).Partner || p.domain(req.Domain).Primary {
		t.Fatal("partner assignment", p)
	}
	t.Run("partner draft can move without touching active subscription role", func(t *testing.T) {
		const host = "draft.example.org"
		dir := t.TempDir()
		save := func(name, value string) {
			t.Helper()
			if err := os.WriteFile(dir+"/"+name, []byte(value), 0600); err != nil {
				t.Fatal(err)
			}
		}
		save("edge.json", fmt.Sprintf(`{"IP":"11.22.33.55","Key":"%s"}`, strings.Repeat("a", 48)))
		t.Setenv("AXOTTLE_FRANCHISE_EDGE", dir+"/edge.json")
		t.Setenv("AXOTTLE_FRANCHISE_EDGES", dir+"/additional.json")
		t.Setenv("AXOTTLE_FRANCHISE_ZONES", "")
		hook := api.delivery.partnerDNS
		api.delivery.partnerDNS = nil
		defer func() { api.delivery.partnerDNS = hook }()
		exec(`UPDATE nodes SET domain='main.example.org' WHERE id='n';
   INSERT INTO franchise_services(id,project_id,revision,draft) VALUES('shop','p',3,'{"Name":"Shop","Connection":"rw","Domain":"draft.example.org","PartnerDomain":true}')`)
		key := policyKey("p", "rw", "shop")
		exec(fmt.Sprintf(`INSERT INTO system_settings(key,value_json) VALUES('%s','{"version":"old","state":"waiting"}')`, key))
		initial := get()
		before := initial.domain(host)
		if !before.Move || before.TXT == "" || before.Node != "gateway" {
			t.Fatal(before)
		}
		cmd := poolRequest{"move", "n", host, initial.Revision}
		request("staff", &cmd, 403)
		exec("UPDATE franchise_services SET revision=revision+1 WHERE id='shop'")
		request("owner", &cmd, 409)
		cmd.Revision = get().Revision
		lock, err := db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Rollback()
		if _, err = lock.Exec("SELECT id FROM franchise_services WHERE id='shop' FOR NO KEY UPDATE"); err != nil {
			t.Fatal(err)
		}
		request("owner", &cmd, 409)
		lock.Rollback()
		request("owner", &cmd, 200)
		request("owner", &cmd, 409)
		p := get()
		d := p.domain(host)
		if d.Kind != "draft" || d.Node != "n" || d.IP != "11.22.33.44" || d.TXT != "" || d.State != "gateway" || !d.Move || p.node("n").Domain != "main.example.org" {
			t.Fatal(d)
		}
		request("owner", &poolRequest{"check", "n", host, p.Revision}, 409)
		var state string
		if err = db.QueryRow("SELECT value_json->>'state' FROM system_settings WHERE key=$1", key).Scan(&state); err != nil || state != "canceled" {
			t.Fatal(state, err)
		}
		save("additional.json", fmt.Sprintf(`[{"Project":"p","Connection":"rw","Node":"n","IP":"11.22.33.44","Key":"%s"}]`, strings.Repeat("b", 48)))
		p = get()
		d = p.domain(host)
		if d.State != "dns" || d.TXT == "" || d.TXT == before.TXT || d.Checked != nil || !p.node("n").PartnerGateway {
			t.Fatal(d)
		}
		draft := franchise.Record{ID: "shop", Project: "p", Draft: franchise.Config{Domain: host, Connection: "rw", PartnerDomain: true}}
		info := franchise.PartnerDNS(t.Context(), db, []franchise.Record{draft})
		if info.Target("shop") != d.IP || info.TXT["shop"] != d.TXT {
			t.Fatal("draft and gateway disagree")
		}
		check(d, false)
		if get().domain(host).State != "ready" {
			t.Fatal("DNS did not verify")
		}
		exec("INSERT INTO franchise_partner_domains VALUES('draft.example.org','shop','squad',now()+interval '10 minutes')")
		if get().domain(host).Move {
			t.Fatal("temporary TLS grant ignored")
		}
		request("owner", &poolRequest{"move", "gateway", host, get().Revision}, 409)
		exec("DELETE FROM franchise_partner_domains; INSERT INTO franchise_claims VALUES ('host:draft.example.org','shop')")
		request("owner", &poolRequest{"move", "gateway", host, get().Revision}, 409)
		exec("DELETE FROM franchise_claims WHERE service='shop'; UPDATE franchise_services SET live=draft,published=revision WHERE id='shop'")
		request("owner", &poolRequest{"move", "gateway", host, get().Revision}, 409)
		exec("UPDATE franchise_services SET live=NULL,published=NULL WHERE id='shop'")
		request("owner", &poolRequest{"move", "gateway", host, get().Revision}, 200)
		back := get().domain(host)
		if back.Node != "gateway" || back.TXT == d.TXT || back.Checked != nil || back.IP != before.IP {
			t.Fatal(back)
		}
		exec("DELETE FROM franchise_services WHERE id='shop'; DELETE FROM system_settings WHERE key='delivery.domain.v1.draft.example.org'; UPDATE nodes SET domain='' WHERE id='n'")
	})
	p = get()
	exec(`INSERT INTO franchise_services(id,project_id,revision,draft) VALUES('f','p',1,'{"Name":"Partner","Connection":"rw","Domain":"partner.example.org","PartnerDomain":true}')`)
	p = get()
	if d := p.domain(req.Domain); d.Kind != "draft" || d.Partner || d.State != "ready" || d.TXT == "" {
		t.Fatal("draft not reserved", p)
	}
	request("owner", &poolRequest{"move", "n", req.Domain, p.Revision}, 409)
	bad := subpool.Entry{Domain: d.Domain, Node: d.Node, IP: d.IP, TXT: d.TXT, CheckedAt: time.Now()}
	if err := api.writePool(t.Context(), "p", "rw", poolRequest{"check", d.Node, d.Domain, p.Revision}, bad); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE franchise_services SET draft='{}' WHERE id='f'`)
	if free := get().domain(req.Domain); free.Partner || free.State != "dns" {
		t.Fatal("stale draft check", free)
	}
	check(d, false)
	exec(`INSERT INTO franchise_claims VALUES('host:partner.example.org','f')`)
	p = get()
	if claim := p.domain(req.Domain); claim.Partner || claim.Move || claim.Kind != "alias" {
		t.Fatal("claim was lost", claim)
	}
	request("owner", &poolRequest{"remove", "gateway", req.Domain, p.Revision}, 409)
	request("owner", &poolRequest{"add", "gateway", "bad.xn--p1ai", p.Revision}, 409)
	request("owner", &poolRequest{"add", "n", "panel.example.org", p.Revision}, 409)
	request("owner", &poolRequest{"add", "n", "sub.example.org", p.Revision}, 200)
	p = get()
	d = p.domain("sub.example.org")
	if p.node("n").Domain != d.Domain || d.TXT == "" || d.Primary {
		t.Fatal(p)
	}
	if !d.Move {
		t.Fatal("unbound assignment stuck")
	}
	request("owner", &poolRequest{"move", "gateway", d.Domain, p.Revision}, 200)
	p = get()
	if next := p.domain(d.Domain); next.Node != "gateway" || next.TXT == d.TXT || next.Partner || p.node("n").Domain != "" {
		t.Fatal("transfer did not invalidate", p)
	}
	request("owner", &poolRequest{"move", "n", d.Domain, p.Revision}, 200)
	d = get().domain(d.Domain)
	check(d, true)
	p = get()
	if !p.domain(d.Domain).Primary || p.domain(d.Domain).Move {
		t.Fatal(p)
	}
	request("owner", &poolRequest{"primary", "n", d.Domain, p.Revision}, 200)
	if p = get(); p.Requested != d.Domain || p.domain(d.Domain).Kind == "main" {
		t.Fatal("staged change misreported", p)
	}
	request("owner", &poolRequest{"remove", "n", d.Domain, p.Revision}, 409)
	request("owner", &poolRequest{"cancel_primary", "n", "wrong.example.org", p.Revision}, 409)
	request("owner", &poolRequest{"cancel_primary", "n", d.Domain, p.Revision}, 200)
	if p = get(); p.Requested != "" || !p.domain(d.Domain).Primary {
		t.Fatal("cancellation affected active binding", p)
	}
	exec(`INSERT INTO agent_tasks(id,node_id,agent_id,kind,created_by,status,payload_json,result_json,finished_at)
 SELECT 'observed',node_id,id,'subscription.check','axottle-delivery','succeeded',
 jsonb_build_object('enrollment',extract(epoch from enrolled_at)::text,'setup_node',true),
 '{"Domain":"sub.example.org","Target":"11.22.33.44","Installed":true,"Synced":true,"Pages":2,"HTTPS":true,"Days":1}',now()
 FROM agents WHERE id='a';
 UPDATE agents SET last_heartbeat_at=now()`)
	if observed := get(); observed.Revision != p.Revision || observed.node("n").Services.CheckedAt == nil ||
		observed.node("n").Services.Subpage != "running" || observed.node("n").Services.Caddy != "running" {
		t.Fatal("observation changed revision or failed to populate services", observed)
	}
	unknown := func(reason string) {
		t.Helper()
		if s := get().node("n").Services; s.CheckedAt != nil || s.Caddy != "unknown" || s.Subpage != "unknown" {
			t.Fatal(reason, s)
		}
	}
	exec(`INSERT INTO agent_tasks(id,node_id,agent_id,kind,created_by,status)
 VALUES('retry','n','a','subscription.check','axottle-delivery','failed')`)
	unknown("newer check failed")
	exec(`DELETE FROM agent_tasks WHERE id='retry';
 UPDATE agent_tasks SET finished_at=now()+interval '1 minute' WHERE id='observed'`)
	unknown("future timestamp")
	exec(`UPDATE agent_tasks SET finished_at=now() WHERE id='observed';
 UPDATE agents SET enrolled_at=now()-interval '10 minutes'`)
	unknown("different registration")
	exec(`UPDATE agent_tasks SET created_at=now()-interval '4 minutes',finished_at=now()-interval '210 seconds',
 payload_json=jsonb_build_object('enrollment',extract(epoch from a.enrolled_at)::text,'setup_node',true)
 FROM agents a WHERE agent_tasks.id='observed' AND a.id='a'`)
	unknown("expired result")
	t.Run("linked controller", func(t *testing.T) {
		cfg := &subpage.Server{Project: "p", Connection: "rw", Domain: d.Domain, Target: "11.22.33.44", Origin: "11.22.33.66", TargetKey: "SHA256:" + strings.Repeat("x", 43)}
		var o poolObservations
		link := adoptionStatus{State: "linked", Online: true, Node: "n"}
		report := subpage.Report{Domain: cfg.Domain, Target: cfg.Target, Origin: cfg.Origin, Current: cfg.Target, Pages: 2, Days: 81, Healthy: true, Ready: true, OriginReady: true, Installed: true, HTTPS: true, Synced: true, CheckedUntil: time.Now().Unix() + 300}
		start := o.beginController()
		o.confirmController(start, cfg, report, link)
		test := func(label string, when time.Time, want bool) {
			t.Helper()
			tx, err := db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			view, err := api.readPool(t.Context(), tx, "p", "rw", cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err = view.readServices(t.Context(), tx, cfg); err != nil {
				t.Fatal(err)
			}
			before := view.Revision
			o.apply(t.Context(), tx, &view, cfg, when)
			services := view.node("n").Services
			if before != view.Revision || (services.CheckedAt != nil) != want || (services.Caddy == "running") != want || (services.Subpage == "running") != want {
				t.Fatal(label, services)
			}
		}
		test("fresh", time.Now(), true)
		test("expired", o.controller.started.Add(3*time.Minute), false)
		exec("UPDATE agents SET enrolled_at=now(),last_heartbeat_at=now()")
		test("replacement", time.Now(), false)
		start = o.beginController()
		o.beginController()
		o.confirmController(start, cfg, report, link)
		test("late", time.Now(), false)
		link.State = "incomplete"
		o.confirmController(o.beginController(), cfg, report, link)
		test("unlinked", time.Now(), false)
	})

	exec("UPDATE agents SET enrolled_at=now()-interval '10 minutes', last_heartbeat_at=now()-interval '5 minutes'")
	if offline := get(); offline.domain(d.Domain).Primary || offline.node("n").Services.Agent != "offline" {
		t.Fatal("offline target")
	}
}

func TestPoolMainObservation(t *testing.T) {
	cfg := &subpage.Server{Project: "p", Connection: "rw", Domain: "main.example.org", Target: "11.22.33.44"}
	var o poolObservations
	calls := 0
	cert := func(_ context.Context, ip, host string) bool { calls++; return ip == cfg.Target && host == cfg.Domain }
	resolver := poolFixtureDNS{ips: []netip.Addr{netip.MustParseAddr(cfg.Target)}}
	o.checkMain(t.Context(), cfg, resolver, cert)
	o.checkMain(t.Context(), cfg, resolver, cert)
	if calls != 1 {
		t.Fatal("duplicate check", calls)
	}
	now := time.Now()
	old, manual := now.Add(-poolCheckTTL), now.Add(time.Second)
	observe := func(project, kind, state string, checked *time.Time, when time.Time) string {
		p := poolView{Project: project, Connection: cfg.Connection, Revision: "a", Domains: []poolDomain{{Kind: kind, Domain: cfg.Domain, IP: cfg.Target, State: state, Checked: checked}}}
		o.apply(t.Context(), nil, &p, cfg, when)
		if p.Revision != "a" || p.Domains[0].Primary || p.Domains[0].Partner {
			t.Fatal("display changed assignment", p)
		}
		return p.Domains[0].State
	}
	if observe("p", "main", "dns", &old, now) != "ready" || observe("p", "draft", "dns", &old, now) != "unknown" ||
		observe("p", "main", "dns", &manual, manual) != "dns" || observe("p", "main", "offline", nil, now) != "offline" ||
		observe("other", "main", "unknown", nil, now) != "unknown" || observe("p", "main", "dns", &old, now.Add(poolCheckTTL)) != "unknown" {
		t.Fatal("incorrect precedence, scope or expiry")
	}
	cfg.Target = "11.22.33.45"
	o.checkMain(t.Context(), cfg, resolver, cert)
	if calls != 1 || observe("p", "main", "ready", nil, time.Now()) != "dns" {
		t.Fatal("unconfirmed DNS")
	}
	resolver.ips = []netip.Addr{netip.MustParseAddr(cfg.Target)}
	o.address = addressObservation{}
	o.checkMain(t.Context(), cfg, resolver, func(context.Context, string, string) bool { return false })
	if observe("p", "main", "dns", nil, time.Now()) != "https" {
		t.Fatal("no certificate")
	}
}
