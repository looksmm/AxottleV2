package nativeengine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

// Use the worker's actual scan and the owner API on two Core instances.
// Only PostgreSQL and the simulated Remnawave catalog are shared.
func TestDeliveryRepairPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("projects secrets admins admin_projects admin_totp sessions remnawave_connections") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	newCore := func() *APIPlane {
		t.Helper()
		core := NewAPIPlane(db, NewAgentPlane(db, nil))
		var err error
		core.Secrets, err = secretstore.New(db, strings.Repeat("x", 36))
		if err != nil {
			t.Fatal(err)
		}
		core.delivery.wake = make(chan struct{}, 1)
		return core
	}
	owner, peer := newCore(), newCore()
	if err := owner.franchises().Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	const squad = "11111111-2222-4333-ba44-555555555555"
	const page = "66666666-7777-4888-a999-000000000000"
	const other = "77777777-3333-4333-aaaa-555555555555"
	exec(fmt.Sprintf(`INSERT INTO projects(id,name) VALUES ('p','Sandbox');
 INSERT INTO admins(id,username,permissions,is_bootstrap_superuser) VALUES ('a','main','["*"]',true);
 INSERT INTO sessions(id,admin_id,token_hash,expires_at) VALUES('session','a','%x',now()+interval '1 hour');
 INSERT INTO admin_projects(admin_id,project_id) VALUES('a','p');
 INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted) VALUES ('rw','p','Test','https://remna.invalid/api/','fixture');
 INSERT INTO franchise_services(id,project_id,revision,draft,live,published) VALUES
 ('one','p',2,'{}','{"Connection":"rw","Domain":"partner.invalid","External":"%s","PartnerDomain":true}',1);
 INSERT INTO franchise_claims(resource,service) VALUES ('host:partner.invalid','one'),('external:%s','one');
 INSERT INTO franchise_setup(service,connection,page,squad) VALUES ('one','rw','%s','%s')`,
		sha256.Sum256([]byte("owner")), squad, squad, page, squad))
	cfg := subpage.Server{
		Project: "p", Connection: "rw", Domain: "main.invalid", Prefix: "sub",
		Target: "192.0.2.10", Origin: "192.0.2.20", Identity: "/test/private-key",
		TargetKey: "SHA256:" + strings.Repeat("t", 43), OriginKey: "SHA256:" + strings.Repeat("o", 43),
	}
	path := filepath.Join(t.TempDir(), "server.json")
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXOTTLE_SUBSCRIPTION_SERVER", path)
	t.Setenv("AXOTTLE_FRANCHISE_EDGE", filepath.Join(t.TempDir(), "absent"))

	// No public DNS, gateway or probe account is involved in this repair.
	resolver, transport := net.DefaultResolver, http.DefaultTransport
	t.Cleanup(func() { net.DefaultResolver, http.DefaultTransport = resolver, transport })
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("offline fixture")
	}}
	sum := sha256.Sum256([]byte("one/rw"))
	name := fmt.Sprintf("FR_%x", sum[:7])
	var active any = page
	writes := 0
	started, resume := make(chan struct{}), make(chan struct{})
	http.DefaultTransport = checkTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "remna.invalid" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("unexpected request outside the fixture")
			return nil, errors.New("unexpected target")
		}
		var data string
		switch r.Method + " " + r.URL.Path {
		case "GET /api/subscription-page-configs":
			data = fmt.Sprintf(`{"configs":[{"uuid":%q,"name":%q}]}`, page, name)
		case "GET /api/external-squads":
			id, _ := json.Marshal(active)
			data = fmt.Sprintf(`{"externalSquads":[{"uuid":%q,"name":%q,"subpageConfigUuid":%s}]}`, squad, name, id)
		case "GET /api/subscription-settings":
			data = "{}"
		case "GET /api/system/metadata":
			data = `{"version":"3.4.5"}`
		case "PATCH /api/external-squads":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 || body["uuid"] != squad || body["subpageConfigUuid"] != page || active != nil {
				t.Error("unexpected change to the squad")
				return nil, errors.New("unexpected change")
			}
			writes++
			if writes == 1 {
				close(started)
				select {
				case <-resume:
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			}
			active = page
			return nil, errors.New("response lost after apply")
		default:
			t.Errorf("unexpected Remnawave request %s %s", r.Method, r.URL.Path)
			return nil, errors.New("unexpected request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"response":` + data + `}`))}, nil
	})
	call := func(core *APIPlane, method, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/subscription-page/server?view=agent&connection_id=rw", strings.NewReader(body))
		r.Header.Set(nativeSessionHeader, "owner")
		r.Header.Set("X-Axottle-Project", "p")
		w := httptest.NewRecorder()
		if !core.Handle(w, r) || w.Code != want {
			t.Fatalf("%s got %d, want %d", method, w.Code, want)
		}
		return w.Body.String()
	}
	read := func(core *APIPlane) deliveryTarget {
		t.Helper()
		var response struct{ Targets []deliveryTarget }
		if json.Unmarshal([]byte(call(core, "GET", "", 200)), &response) != nil || len(response.Targets) != 2 || response.Targets[1].ID != "one" {
			t.Fatal("missing publication")
		}
		return response.Targets[1]
	}
	check := func(core *APIPlane, auto bool, link, squadState string) string {
		t.Helper()
		row := read(core)
		if row.Auto != auto || row.Sample == nil || row.Sample.Link != link || row.Sample.Inspection == nil || row.Sample.Inspection.Settings.Squad != squadState {
			t.Fatalf("want auto=%t, link=%s, squad=%s, got auto=%t, sample=%+v", auto, link, squadState, row.Auto, row.Sample)
		}
		return row.Version
	}
	change := func(action, version string, want int) {
		t.Helper()
		call(owner, "POST", fmt.Sprintf(`{"action":%q,"version":%q,"id":"one"}`, action, version), want)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	owner.checkDelivery(ctx, cfg)
	version := check(owner, false, "linked", "linked")
	change("enable", version, 200)
	if len(owner.delivery.wake) != 1 || !read(peer).Auto {
		t.Fatal("missing wake or consent on the other instance")
	}
	<-owner.delivery.wake
	active = nil
	done := make(chan struct{})
	go func() {
		defer close(done)
		peer.checkDelivery(ctx, cfg)
	}()
	finish := sync.OnceFunc(func() {
		close(resume)
		<-done
	})
	defer finish()
	select {
	case <-started:
	case <-done:
		t.Fatalf("approved repair did not start, sample=%+v", read(peer).Sample)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// While the PATCH is in flight, a second scan must not write or
	// report success. The same lock must reject a policy change.
	change("disable", version, 409)
	owner.checkDelivery(ctx, cfg)
	check(owner, true, "unavailable", "changed")
	finish()
	check(peer, true, "restored", "linked")
	owner.checkDelivery(ctx, cfg)
	check(owner, true, "linked", "linked")

	active = other
	peer.checkDelivery(ctx, cfg)
	check(peer, true, "manual", "changed")
	if active != other {
		t.Fatal("manual assignment overwritten")
	}

	// Simulate republication after a replica has read the old inventory.
	old, err := peer.deliveryTargets(ctx, cfg)
	if err != nil || len(old) != 2 {
		t.Fatal("missing previous inventory")
	}
	active = nil
	exec("UPDATE franchise_services SET published=revision WHERE id='one'")
	if peer.deliveryLink(ctx, cfg, old[1]) != "changed" {
		t.Fatal("stale worker used the old approval")
	}
	change("enable", version, 409)
	owner.checkDelivery(ctx, cfg)
	next := check(owner, false, "unbound", "changed")

	// A scan started before a successful opt-out must re-read the policy.
	change("enable", next, 200)
	pending, err := peer.deliveryTargets(ctx, cfg)
	if err != nil || len(pending) != 2 || !read(peer).Auto {
		t.Fatal("second publication was not authorized")
	}
	change("disable", next, 200)
	if peer.deliveryLink(ctx, cfg, pending[1]) != "unbound" {
		t.Fatal("stale worker ignored opt-out")
	}
	peer.checkDelivery(ctx, cfg)
	check(peer, false, "unbound", "changed")
	var audits int
	err = db.QueryRow(`SELECT count(*) FROM audit_log WHERE actor_type='system' AND actor_id='delivery-agent'
 AND resource_id='one' AND action='delivery.reconcile' AND status='ok' AND metadata_json->>'result'='restored'`).Scan(&audits)
	if err != nil || audits != 1 || writes != 1 || active != nil {
		t.Fatalf("expected a single confirmed repair and a blank new publication, writes=%d audits=%d err=%v", writes, audits, err)
	}
}
