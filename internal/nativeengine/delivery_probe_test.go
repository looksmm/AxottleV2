package nativeengine

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

func TestDeliveryProbePostgres(t *testing.T) {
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
	if err := api.franchises().Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	const squad = "11111111-2222-4333-ba44-555555555555"
	exec(fmt.Sprintf(`INSERT INTO projects(id,name) VALUES ('p','Sandbox');
 INSERT INTO admins(id,username,permissions,is_bootstrap_superuser) VALUES ('a','main','["*"]',true),('b','staff','["*"]',false);
 INSERT INTO sessions(id,admin_id,token_hash,expires_at) VALUES ('s1','a','%x',now()+interval '1 hour'),('s2','b','%x',now()+interval '1 hour');
 INSERT INTO admin_projects(admin_id,project_id) VALUES('a','p'),('b','p');
 INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted) VALUES ('rw','p','Test','https://remna.invalid/api/','fixture');
 INSERT INTO franchise_services(id,project_id,revision,draft,live,published) VALUES
 ('one','p',2,'{}','{"Connection":"rw","Domain":"partner.invalid","External":"%s","PartnerDomain":true}',1);
 INSERT INTO franchise_claims(resource,service) VALUES ('host:partner.invalid','one'),('external:%s','one')`,
		sha256.Sum256([]byte("owner")), sha256.Sum256([]byte("operator")), squad, squad))
	cfg := subpage.Server{Project: "p", Connection: "rw", Domain: "main.invalid", Prefix: "sub",
		Target: "192.0.2.10", Origin: "192.0.2.20", Identity: "/test/private-key",
		TargetKey: "SHA256:" + strings.Repeat("t", 43), OriginKey: "SHA256:" + strings.Repeat("o", 43)}
	path := filepath.Join(t.TempDir(), "server.json")
	t.Setenv("AXOTTLE_SUBSCRIPTION_SERVER", path)
	save := func() {
		data, _ := json.Marshal(cfg)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save()
	const name = "service_account_fixture"
	const short = "fixture_private_link"
	var group, tag string
	calls := 0
	var duringRead func()
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	http.DefaultTransport = checkTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.String() != "https://remna.invalid/api/users/by-username/"+name {
			t.Fatal("unexpected external call")
		}
		calls++
		if duringRead != nil {
			duringRead()
			duringRead = nil
		}
		data := fmt.Sprintf(`{"response":{"id":8,"username":%q,"shortUuid":%q,"tag":%q,"externalSquadUuid":%q,"hwidDeviceLimit":0,"status":"ACTIVE","subscriptionUrl":%q}}`, name, short, tag, group, cfg.ProbeBase()+short)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})
	call := func(who, view string, p *probeChange, want int) string {
		t.Helper()
		method, body := "GET", ""
		if p != nil {
			method = "POST"
			raw, _ := json.Marshal(p)
			body = string(raw)
		}
		r := httptest.NewRequest(method, "/api/v1/subscription-page/server?connection_id=rw&view="+view, strings.NewReader(body))
		r.Header.Set(nativeSessionHeader, who)
		r.Header.Set("X-Axottle-Project", "p")
		w := httptest.NewRecorder()
		if !api.Handle(w, r) || w.Code != want || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s %s: got %d want %d", who, view, w.Code, want)
		}
		for _, hidden := range []string{name, short, squad, "id:8"} {
			if strings.Contains(w.Body.String(), hidden) {
				t.Fatal("private account details in response")
			}
		}
		return w.Body.String()
	}
	read := func(index int, source string) probeChange {
		t.Helper()
		var rows struct{ Targets []deliveryTarget }
		if err := json.Unmarshal([]byte(call("owner", "agent", nil, 200)), &rows); err != nil || len(rows.Targets) != 2 {
			t.Fatal("missing targets", err)
		}
		row := rows.Targets[index]
		if source == "" && row.ProbeConfig == nil {
			return probeChange{}
		}
		if row.ProbeConfig == nil || row.ProbeConfig.Source != source || len(row.ProbeConfig.Revision) != 64 {
			t.Fatal("incorrect source for", index, source)
		}
		change := probeChange{ID: row.ID, Version: row.Version, Revision: row.ProbeConfig.Revision, Action: "clear"}
		if source == "none" {
			change.Action, change.Dedicated, change.Username = "assign", true, name
		}
		return change
	}
	post := func(p probeChange, want int) { t.Helper(); call("owner", "probe", &p, want) }
	first := read(0, "none")
	call("owner", "probe", nil, 405)
	call("operator", "probe", &first, 403)
	invalid := first
	invalid.Dedicated = false
	post(invalid, 400)
	if calls != 0 {
		t.Fatal("unexpected account lookup")
	}
	post(first, 422)
	tag = "AXOTTLE_PROBE"
	duringRead = func() { exec("UPDATE remnawave_connections SET name='Updated' WHERE id='rw'") }
	post(first, 409)
	duringRead = func() { exec("UPDATE admins SET is_bootstrap_superuser=false WHERE id='a'") }
	post(first, 403)
	exec("UPDATE admins SET is_bootstrap_superuser=true WHERE id='a'")
	exec("ALTER TABLE audit_log ADD CONSTRAINT block_probe CHECK(action<>'delivery.probe.assign')")
	post(first, 503)
	var n int
	if err := db.QueryRow("SELECT count(*) FROM secrets").Scan(&n); err != nil || n != 0 {
		t.Fatal("assignment survived rolled back audit", err)
	}
	exec("ALTER TABLE audit_log DROP CONSTRAINT block_probe")
	post(first, 200)
	post(first, 409)
	clear := read(0, "panel")
	targets, err := api.deliveryTargets(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	account, err := api.probeAccount(t.Context(), cfg, targets[0])
	if err != nil || account == nil || account.Username != name || account.Identity != "id:8" {
		t.Fatal("wrong stored account", err)
	}
	api.delivery.samples = map[string]deliverySample{targets[0].key: {Checked: time.Now().Unix()}}
	exec("UPDATE remnawave_connections SET api_token_encrypted='rotated' WHERE id='rw'")
	rotated, err := api.deliveryTargets(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	api.delivery.attach(rotated, time.Now())
	if rotated[0].Sample != nil || !sameProbe(targets[0], rotated[0]) {
		t.Fatal("rotation must invalidate only the sample")
	}
	api.delivery.samples = map[string]deliverySample{rotated[0].key: {Checked: time.Now().Unix()}}
	cfg.ProbeUser = "from-file"
	save()
	read(0, "file")
	post(clear, 409)
	cfg.ProbeUser = ""
	save()
	before := calls
	post(clear, 200)
	post(clear, 409)
	post(first, 409)
	if calls != before {
		t.Fatal("clear or stale replay contacted Remnawave")
	}
	fresh := read(0, "none")
	if first.Revision == fresh.Revision {
		t.Fatal("reused consent after clear")
	}
	targets, err = api.deliveryTargets(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	api.delivery.attach(targets, time.Now())
	if targets[0].Sample != nil {
		t.Fatal("retained old probe results")
	}
	partner := read(1, "none")
	post(partner, 422)
	group = squad
	duringRead = func() {
		exec(`INSERT INTO franchise_setup(service,connection,page,squad) VALUES ('one','rw','66666666-7777-4888-a999-000000000000','` + squad + `')`)
	}
	post(partner, 409)
	partner = read(1, "none")
	duringRead = func() { exec("UPDATE franchise_services SET published=2 WHERE id='one'") }
	post(partner, 409)
	partner = read(1, "none")
	post(partner, 200)
	read(1, "panel")
	read(0, "none")
	exec("UPDATE franchise_services SET published=3 WHERE id='one'")
	read(1, "none")
	cfg.CheckOnly = true
	save()
	read(0, "")
	post(fresh, 403)
	for _, table := range []string{"system_settings", "audit_log"} {
		if err := db.QueryRow("SELECT count(*) FROM "+table+" x WHERE row_to_json(x)::text LIKE ANY (ARRAY[$1,$2])", "%"+name+"%", "%"+short+"%").Scan(&n); err != nil || n != 0 {
			t.Fatal("private data in", table, err)
		}
	}
}
