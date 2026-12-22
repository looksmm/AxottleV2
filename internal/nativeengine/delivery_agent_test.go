package nativeengine

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2/internal/franchise"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

func TestDeliveryAgentScope(t *testing.T) {
	all := []deliveryTarget{
		{Kind: "main", Domain: "main.example.org"},
		{Kind: "published", Domain: "partner.example.org", ID: "live"},
		{Kind: "draft", Domain: "partner.example.org", ID: "new"},
	}
	for _, invalid := range []string{"domain=main.example.org", "kind=draft", "domain=&kind=", "domain=main.example.org&kind=partner",
		"domain=main.example.org&kind=main&kind=main", "domain=main.example.org&domain=other.example.org&kind=main",
		"domain=bad%2Fname&kind=main", "domain=%ZZ&kind=%XX"} {
		r := httptest.NewRequest("GET", "/?view=agent&"+invalid, nil)
		if _, ok := readDeliveryAgentScope(r); ok {
			t.Errorf("accepted incomplete or invalid filter %q", invalid)
		}
	}
	for _, want := range all {
		r := httptest.NewRequest("GET", "/?domain="+want.Domain+"&kind="+want.Kind, nil)
		scope, ok := readDeliveryAgentScope(r)
		got, unique := scope.selectTargets(all)
		if !ok || !unique || len(got) != 1 || got[0].Kind != want.Kind || got[0].ID != want.ID {
			t.Fatalf("wrong selection for %s", want.Kind)
		}
	}
	scope := deliveryAgentScope{domain: "partner.example.org", kind: "draft"}
	if selected, unique := scope.selectTargets(all[:2]); !unique || selected == nil || len(selected) != 0 {
		t.Fatal("an absent role must produce an empty list")
	}
	if _, unique := scope.selectTargets(append(all, all[2])); unique {
		t.Fatal("ambiguous roles must not expose controls")
	}
}

func TestDeliveryAgentAPIPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("projects secrets admins admin_projects admin_totp sessions remnawave_connections") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	api := NewAPIPlane(db, NewAgentPlane(db, nil))
	var err error
	api.Secrets, err = secretstore.New(db, strings.Repeat("x", 36))
	if err != nil {
		t.Fatal(err)
	}
	if err = api.franchises().Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	const squad = "11111111-2222-4333-ba44-555555555555"
	const page = "66666666-7777-4888-a999-000000000000"
	exec(fmt.Sprintf(`INSERT INTO projects(id,name) VALUES ('p','Sandbox'),('q','Other');
 INSERT INTO admins(id,username,permissions,is_bootstrap_superuser) VALUES
 ('a','main','["*"]',true),('b','staff','["subscription_page.view","subscription_page.deploy","remnawave.manage","nodes.operate","settings.manage","subscribers.manage"]',false);
 INSERT INTO sessions(id,admin_id,token_hash,expires_at) VALUES('s1','a','%x',now()+interval '1 hour'),('s2','b','%x',now()+interval '1 hour');
 INSERT INTO admin_projects(admin_id,project_id) VALUES('a','p'),('b','p');
 INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted) VALUES
 ('rw','p','Live','https://private-remna.example/api/','fixture-not-for-ui'),('other','q','Other','https://other.invalid','');
 INSERT INTO franchise_services(id,project_id,revision,draft,live,published) VALUES
 ('one','p',2,'{}','{"Connection":"rw","Domain":"partner.example.org","External":"%s","PartnerDomain":true}',1),
 ('two','q',1,'{"Connection":"rw","Domain":"foreign.example.org","PartnerDomain":true}',NULL,NULL);
 INSERT INTO franchise_claims(resource,service) VALUES ('host:partner.example.org','one'),('external:%s','one');
 INSERT INTO franchise_setup(service,connection,page,squad) VALUES ('one','rw','%s','%s')`,
		sha256.Sum256([]byte("owner")), sha256.Sum256([]byte("operator")), squad, squad, page, squad))
	cfg := subpage.Server{
		Project: "p", Connection: "rw", Domain: "main.example.org", Prefix: "sub",
		Target: "192.0.2.10", Origin: "192.0.2.20", Identity: "/test/private-key",
		TargetKey: "SHA256:" + strings.Repeat("t", 43), OriginKey: "SHA256:" + strings.Repeat("o", 43),
		ProbeUser: "private-probe", PartnerProbes: &map[string]string{"partner.example.org": "partner-probe"},
	}
	path := filepath.Join(t.TempDir(), "server.json")
	t.Setenv("AXOTTLE_SUBSCRIPTION_SERVER", path)
	save := func() {
		t.Helper()
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save()
	// Use a synthetic cache and no running worker. Even a successful POST
	// must only wake the worker and must not make any network requests.
	api.delivery.wake = make(chan struct{}, 1)
	const endpoint = "/api/v1/subscription-page/server?view=agent&connection_id="
	call := func(who, method, connection, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, endpoint+connection, strings.NewReader(body))
		r.Header.Set(nativeSessionHeader, who)
		r.Header.Set("X-Axottle-Project", "p")
		w := httptest.NewRecorder()
		if !api.Handle(w, r) || w.Code != want || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s %s: got %d, want %d with no-store", who, method, w.Code, want)
		}
		raw := w.Body.String()
		for _, private := range []string{squad, page, "fixture-not-for-ui", "private-remna", "foreign.example.org", cfg.Target, cfg.Origin, cfg.Identity, "SHA256:", cfg.ProbeUser, "partner-probe"} {
			if strings.Contains(raw, private) {
				t.Fatalf("%s %s returned private or out-of-project data", who, method)
			}
		}
		successfulChange := method == "POST" && want == 200
		if (len(api.delivery.wake) != 0) != successfulChange {
			t.Fatalf("unexpected worker wake state for status %d", want)
		}
		if successfulChange {
			<-api.delivery.wake
		}
		return raw
	}
	read := func() deliveryTarget {
		t.Helper()
		var res struct {
			Project     string `json:"project_id"`
			Connection  string `json:"connection_id"`
			Period, TTL int
			Targets     []deliveryTarget
		}
		if err := json.Unmarshal([]byte(call("owner", "GET", "rw", "", 200)), &res); err != nil {
			t.Fatal(err)
		}
		if res.Project != "p" || res.Connection != "rw" || res.Period != 300 || res.TTL != 660 || len(res.Targets) != 2 {
			t.Fatal("wrong project, schedule or inventory size")
		}
		main, partner := res.Targets[0], res.Targets[1]
		if main.Kind != "main" || main.Domain != cfg.Domain || main.Managed || main.Auto || partner.Kind != "published" || partner.ID != "one" || partner.Domain != "partner.example.org" || len(partner.Version) != 64 {
			t.Fatal("unexpected main or partner identity")
		}
		return partner
	}
	for ip, want := range map[string]string{"": "unknown", cfg.Target: "shared", "192.0.2.99": "separate"} {
		file := filepath.Join(t.TempDir(), "gateway.json")
		t.Setenv("AXOTTLE_FRANCHISE_EDGE", file)
		if ip != "" {
			if err := os.WriteFile(file, []byte(fmt.Sprintf(`{"IP":"%s","Key":"%s"}`, ip, strings.Repeat("x", 40))), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if got := read().EdgePlacement; got != want {
			t.Fatalf("placement %q want %q", got, want)
		}
	}
	t.Setenv("AXOTTLE_FRANCHISE_EDGE", filepath.Join(t.TempDir(), "absent.json"))
	change := func(action, version string) string {
		return fmt.Sprintf(`{"action":%q,"id":"one","version":%q}`, action, version)
	}
	post := func(action, version string, want int) {
		t.Helper()
		raw := call("owner", "POST", "rw", change(action, version), want)
		if want == 200 {
			var res map[string]string
			if json.Unmarshal([]byte(raw), &res) != nil || res["action"] != action || res["id"] != "one" || res["project_id"] != "p" || res["connection_id"] != "rw" {
				t.Fatal("wrong acknowledgement for delivery change")
			}
		}
	}
	audit := func(enable, disable int) {
		t.Helper()
		var n, e, d int
		err := db.QueryRow(`SELECT count(*), count(*) FILTER (WHERE action='delivery.enable'), count(*) FILTER (WHERE action='delivery.disable')
 FROM audit_log WHERE actor_type='admin' AND actor_id='a' AND status='ok' AND resource_type='franchise'
 AND resource_id='one' AND metadata_json='{"project_id":"p"}'::jsonb`).Scan(&n, &e, &d)
		if err != nil || n != enable+disable || e != enable || d != disable {
			t.Fatalf("audit: got %d/%d/%d, want %d enables, %d disables: %v", n, e, d, enable, disable, err)
		}
	}

	initial := read()
	if !initial.Managed || initial.Auto || initial.Sample != nil {
		t.Fatal("unexpected default policy or cached result")
	}
	v := initial.Version
	body := change("enable", v)
	const published = "rw&domain=partner.example.org&kind=published"
	const main = "rw&domain=main.example.org&kind=main"
	readScoped := func(query, want, other string) deliveryTarget {
		t.Helper()
		raw := call("owner", "GET", query, "", 200)
		var data struct{ Targets []deliveryTarget }
		if strings.Contains(raw, other) || json.Unmarshal([]byte(raw), &data) != nil ||
			len(data.Targets) != 1 || data.Targets[0].Domain != want {
			t.Fatal("single-domain view returned the wrong inventory")
		}
		return data.Targets[0]
	}
	readScoped(main, cfg.Domain, initial.Domain)
	if row := readScoped(published, initial.Domain, cfg.Domain); row.Version != v || row.Auto {
		t.Fatal("single-domain view lost the original action version or changed policy")
	}
	for _, query := range []string{"rw&domain=partner.example.org&kind=draft", "rw&domain=foreign.example.org&kind=draft"} {
		raw := call("owner", "GET", query, "", 200)
		if !strings.Contains(raw, `"targets":[]`) || strings.Contains(raw, initial.Domain) || strings.Contains(raw, cfg.Domain) {
			t.Fatal("missing or out-of-project address fell back to the full inventory")
		}
	}
	call("operator", "GET", published, "", 403)
	call("owner", "GET", "rw&domain=partner.example.org", "", 400)
	call("owner", "POST", main, body, 409)
	call("operator", "GET", "rw", "", 403)
	call("operator", "POST", "rw", body, 403)
	call("owner", "GET", "other", "", 404)
	call("owner", "POST", "other", body, 404)
	call("owner", "GET", "rw&partner=one", "", 403)
	call("owner", "POST", "rw", strings.TrimSuffix(body, "}")+`,"url":"https://ignored.invalid"}`, 400)
	call("owner", "POST", "rw", body+"{}", 400)
	post("prepare", v, 409)
	post("disable", v, 409)
	// A second Core instance must not change consent during a repair.
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := lockDelivery(t.Context(), tx, policyKey("p", "rw", initial.ID)); err != nil {
		t.Fatal(err)
	}
	post("enable", v, 409)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	audit(0, 0)

	call("owner", "POST", published, body, 200)
	if !readScoped(published, initial.Domain, cfg.Domain).Auto {
		t.Fatal("single-domain refresh did not reflect the action")
	}
	post("enable", v, 409)
	exec("ALTER TABLE audit_log ADD CONSTRAINT block_disable CHECK (action<>'delivery.disable')")
	post("disable", v, 503)
	if !read().Auto {
		t.Fatal("failed audit did not roll back policy")
	}
	audit(1, 0)
	exec("ALTER TABLE audit_log DROP CONSTRAINT block_disable")
	post("disable", v, 200)
	if read().Auto {
		t.Fatal("explicit opt-out ignored")
	}
	audit(1, 1)
	post("enable", v, 200)

	targets, err := api.deliveryTargets(t.Context(), cfg)
	if err != nil || len(targets) != 2 {
		t.Fatalf("load cache keys: %v", err)
	}
	key := targets[1].key
	now := time.Now()
	api.delivery.samples = map[string]deliverySample{}
	for _, at := range []time.Time{now.Add(-deliveryTTL), now.Add(time.Hour)} {
		api.delivery.samples[key] = deliverySample{Checked: at.Unix(), Link: "linked"}
		if read().Sample != nil {
			t.Fatal("stale or future sample returned")
		}
	}
	api.delivery.samples[key] = deliverySample{Checked: now.Unix(), Link: "linked", Inspection: &subpage.Inspection{Checked: now.Unix(), Domain: initial.Domain, Probe: "ok"}}
	if scoped := readScoped(published, initial.Domain, cfg.Domain); scoped.Sample == nil || scoped.Sample.Link != "linked" {
		t.Fatal("single-domain view lost the cached measurement")
	}
	readScoped(main, cfg.Domain, initial.Domain)
	exec("UPDATE franchise_services SET revision=revision+1 WHERE id='one'")
	if p := read(); !p.Auto || p.Version != v || p.Sample == nil || p.Sample.Link != "linked" || p.Sample.Inspection == nil || p.Sample.Inspection.Domain != p.Domain {
		t.Fatal("draft edit reset consent or hid a fresh measurement of the live publication")
	}

	exec("UPDATE franchise_services SET published=revision WHERE id='one'")
	next := read()
	if next.Auto || next.Version == v || next.Sample != nil {
		t.Fatal("new publication inherited consent or a cached sample")
	}
	post("enable", v, 409)
	post("enable", next.Version, 200)
	if !read().Auto {
		t.Fatal("new consent ignored")
	}
	exec("UPDATE remnawave_connections SET api_url='https://private-remna-2.example/api' WHERE id='rw'")
	moved := read()
	if moved.Auto || moved.Version == next.Version {
		t.Fatal("different Remnawave destination inherited consent")
	}
	post("enable", next.Version, 409)
	post("enable", moved.Version, 200)
	cfg.CheckOnly = true
	save()
	only := read()
	if only.Auto || only.Managed || only.Version == moved.Version {
		t.Fatal("check-only server exposed write controls")
	}
	post("enable", only.Version, 403)
	post("disable", moved.Version, 403)
	post("prepare", only.Version, 403)
	audit(4, 1)

	cfg.CheckOnly = false
	save()
	exec(`INSERT INTO franchise_services(id,project_id,revision,draft)
 VALUES ('new','p',2,'{"Connection":"rw","Domain":"pending.example.org","PartnerDomain":true}')`)
	api.delivery.partnerDNS = func([]franchise.Record) franchise.DNSInfo {
		return franchise.DNSInfo{IP: "11.22.33.55", TXT: map[string]string{"new": "test-proof"}}
	}
	const draft = "rw&domain=pending.example.org&kind=draft"
	pending := readScoped(draft, "pending.example.org", initial.Domain)
	if !pending.CanSchedule || pending.Scheduled || pending.TXT != "test-proof" {
		t.Fatal("filtered draft is missing its schedule control or DNS proof")
	}
	schedule := fmt.Sprintf(`{"action":"schedule","id":"new","version":%q}`, pending.Version)
	call("owner", "POST", published, schedule, 409)
	call("owner", "POST", draft, schedule, 200)
	if !readScoped(draft, pending.Domain, cfg.Domain).Scheduled {
		t.Fatal("filtered draft did not reflect the new schedule")
	}
}
