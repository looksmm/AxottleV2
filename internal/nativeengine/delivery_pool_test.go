package nativeengine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2/internal/franchise"
	"github.com/looksmm/AxottleV2/internal/subpool"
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

func TestDeliveryPoolPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("admins admin_projects admin_totp sessions remnawave_connections secrets franchise_services franchise_claims node_domains") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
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
	exec("UPDATE agents SET last_heartbeat_at=now()-interval '10 minutes'")
	if get().domain(d.Domain).Primary {
		t.Fatal("offline target")
	}
}
