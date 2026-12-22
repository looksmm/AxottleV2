package franchise

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

const deliveryTestBase = "https://remna.example.org"

type deliveryFixture struct {
	pages, groups obj
	partial       string
	reads, writes int
	beforeGroups  func(int)
	onPatch       func()
}

func newDeliveryFixture(t *testing.T, name string) *deliveryFixture {
	t.Helper()
	f := &deliveryFixture{
		pages:  obj{"configs": []Option{{ID: primary, Name: name}}},
		groups: obj{"externalSquads": []obj{{"uuid": external, "name": name, "subpageConfigUuid": nil}}},
	}
	old := remoteClient
	t.Cleanup(func() { remoteClient = old })
	remoteClient = &http.Client{Transport: roundtrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "remna.example.org" || req.URL.RawQuery != "" || req.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatal("unexpected target or authentication")
		}
		list := func(data obj) (*http.Response, error) {
			res, err := response(string(Encode(obj{"response": data})))
			if f.partial == req.URL.Path {
				res.StatusCode = http.StatusPartialContent
			}
			return res, err
		}
		switch req.Method + " " + req.URL.Path {
		case "GET /api/subscription-page-configs":
			return list(f.pages)
		case "GET /api/external-squads":
			f.reads++
			if f.beforeGroups != nil {
				f.beforeGroups(f.reads)
			}
			return list(f.groups)
		case "PATCH /api/external-squads":
			var body obj
			if json.NewDecoder(req.Body).Decode(&body) != nil || len(body) != 2 || body["uuid"] != external || body["subpageConfigUuid"] != primary || f.onPatch == nil {
				t.Fatal("unexpected mutation")
			}
			f.writes++
			f.onPatch()
			return nil, errors.New("lost response")
		default:
			t.Fatal("unexpected API call")
			return nil, errRemote
		}
	})}
	return f
}

func (f *deliveryFixture) group() obj { return f.groups["externalSquads"].([]obj)[0] }

func TestDeliveryPageInventory(t *testing.T) {
	d := DeliveryDomain{Page: primary, Squad: external}
	const name = "FR_example"
	for _, test := range []struct {
		name, want string
		change     func(*deliveryFixture)
	}{
		{"null", "unbound", func(f *deliveryFixture) {}},
		{"empty", "unbound", func(f *deliveryFixture) { f.group()["subpageConfigUuid"] = "" }},
		{"with totals", "linked", func(f *deliveryFixture) {
			f.pages["total"], f.groups["total"], f.group()["subpageConfigUuid"] = 1, 1, primary
		}},
		{"adopted squad", "manual", func(f *deliveryFixture) { f.group()["subpageConfigUuid"] = wl }},
		{"renamed squad", "manual", func(f *deliveryFixture) { f.group()["name"] = "custom" }},
		{"other uuid", "manual", func(f *deliveryFixture) { f.group()["uuid"] = wl }},
		{"missing squad", "manual", func(f *deliveryFixture) { f.groups["externalSquads"] = []obj{} }},
		{"renamed page", "manual", func(f *deliveryFixture) { f.pages["configs"] = []Option{{ID: primary, Name: "custom"}} }},
		{"missing page", "manual", func(f *deliveryFixture) { f.pages["configs"] = []Option{} }},
		{"duplicate page name", "manual", func(f *deliveryFixture) {
			f.pages["configs"] = []Option{{ID: primary, Name: name}, {ID: wl, Name: name}}
		}},
		{"shared page", "manual", func(f *deliveryFixture) {
			f.groups["externalSquads"] = []obj{f.group(), {"uuid": wl, "name": "other", "subpageConfigUuid": primary}}
		}},
		{"duplicate squad", "manual", func(f *deliveryFixture) {
			f.groups["externalSquads"] = []obj{f.group(), f.group()}
		}},
		{"partial pages", "unavailable", func(f *deliveryFixture) { f.pages["total"] = 2 }},
		{"partial squads", "unavailable", func(f *deliveryFixture) { f.groups["total"] = 2 }},
		{"206 pages", "unavailable", func(f *deliveryFixture) { f.partial = "/api/subscription-page-configs" }},
		{"206 squads", "unavailable", func(f *deliveryFixture) { f.partial = "/api/external-squads" }},
		{"invalid total", "unavailable", func(f *deliveryFixture) { f.groups["total"] = nil }},
		{"missing name", "unavailable", func(f *deliveryFixture) { delete(f.group(), "name") }},
		{"missing field", "unavailable", func(f *deliveryFixture) { delete(f.group(), "subpageConfigUuid") }},
		{"invalid field", "unavailable", func(f *deliveryFixture) { f.group()["subpageConfigUuid"] = false }},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newDeliveryFixture(t, name)
			test.change(f)
			state, err := (remote{deliveryTestBase + "/api", "fixture"}).deliveryLink(t.Context(), d, name, true)
			if state != test.want || (err != nil) != (state == "unavailable") {
				t.Fatalf("got %s, %v", state, err)
			}
		})
	}
}

func TestReconcileDeliveryPagePostgres(t *testing.T) {
	s := paidJourneyService(t)
	ctx := t.Context()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.DB.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	pid, cid, id := uid(), uid(), uid()
	s.Resolve = func(_ context.Context, project, conn string) (string, string, string, error) {
		if project != pid || conn != cid {
			t.Fatal("read an unrelated connection")
		}
		return cid, deliveryTestBase + "/api", "fixture", nil
	}
	exec("CREATE TABLE system_settings (LIKE public.system_settings INCLUDING ALL)")
	exec("CREATE TABLE remnawave_connections (id text PRIMARY KEY,project_id text,api_url text)")
	exec("INSERT INTO projects(id,name) VALUES($1,$1)", pid)
	exec("INSERT INTO remnawave_connections VALUES($1,$2,$3)", cid, pid, deliveryTestBase+"/")
	live := Config{Connection: cid, Domain: "partner.example.org", External: external, PartnerDomain: true}
	exec(`INSERT INTO franchise_services(id, project_id, revision, draft, live, published) VALUES($1,$2,3,'{}',$3,2)`, id, pid, Encode(live))
	exec("INSERT INTO franchise_claims(resource,service) VALUES ($1,$3),($2,$3)", "host:"+live.Domain, "external:"+external, id)
	exec("INSERT INTO franchise_setup(service,connection,page,squad) VALUES($1,$2,$3,$4)", id, cid, primary, external)
	domains, err := s.DeliveryDomains(ctx, pid, cid, id)
	if err != nil || len(domains) != 1 || domains[0].Published != "2" {
		t.Fatal("expected current publication")
	}
	d := domains[0]
	f := newDeliveryFixture(t, "FR_"+hash(id + "/" + cid)[:14])
	check := func(apply bool, want string) {
		t.Helper()
		got, err := s.ReconcileDeliveryPage(ctx, pid, cid, d, deliveryTestBase+"/api/", apply)
		if got != want || (err != nil) != (want == "changed" || want == "unavailable") {
			t.Fatalf("want %s, got %s, %v", want, got, err)
		}
		if err != nil && (strings.Contains(err.Error(), primary) || strings.Contains(err.Error(), id) || strings.Contains(err.Error(), "fixture")) {
			t.Fatal("private detail in error")
		}
	}
	for _, stale := range []DeliveryDomain{
		{ID: id, Domain: d.Domain, Page: primary, Squad: external, Published: "1", Partner: true},
		{ID: id, Domain: d.Domain, Page: primary, Squad: external, Published: "2"},
		{ID: id, Domain: d.Domain, Page: wl, Squad: external, Published: "2", Partner: true},
	} {
		if got, _ := s.ReconcileDeliveryPage(ctx, pid, cid, stale, deliveryTestBase, true); got != "changed" {
			t.Fatal("accepted obsolete approval")
		}
	}
	if got, _ := s.ReconcileDeliveryPage(ctx, pid, cid, d, "https://other.example.org", true); got != "changed" {
		t.Fatal("accepted another Remnawave address")
	}
	if got, _ := s.ReconcileDeliveryPage(ctx, "foreign", cid, d, deliveryTestBase, true); got != "changed" || f.reads != 0 {
		t.Fatal("unexpected remote read")
	}
	check(false, "unbound")
	f.groups["externalSquads"] = []obj{f.group(), {"uuid": wl, "name": "other"}}
	check(false, "unbound")
	check(true, "unavailable")
	f.group()["subpageConfigUuid"] = primary
	check(false, "linked")
	f.groups["externalSquads"] = []obj{f.group()}
	f.group()["subpageConfigUuid"] = wl
	check(false, "manual")
	check(true, "manual")
	f.group()["subpageConfigUuid"] = nil
	f.beforeGroups = func(int) { exec("UPDATE remnawave_connections SET api_url=api_url") }
	check(true, "changed")
	f.beforeGroups = func(int) { exec("UPDATE franchise_services SET published=3 WHERE id=$1", id) }
	check(true, "changed")
	exec("UPDATE franchise_services SET published=2 WHERE id=$1", id)
	f.reads = 0
	f.beforeGroups = func(read int) {
		if read == 2 {
			f.group()["subpageConfigUuid"] = wl
		}
	}
	check(true, "manual")
	f.group()["subpageConfigUuid"] = nil
	f.beforeGroups = nil
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "SELECT FROM franchise_services WHERE id=$1 FOR NO KEY UPDATE", id); err != nil {
		t.Fatal(err)
	}
	check(true, "unavailable")
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	f.onPatch = func() {}
	check(true, "unavailable")
	if f.writes != 1 {
		t.Fatal("retried uncertain PATCH")
	}
	f.onPatch = func() {
		var pg *pgconn.PgError
		_, err := s.DB.ExecContext(ctx, "SELECT FROM franchise_services WHERE id=$1 FOR NO KEY UPDATE NOWAIT", id)
		if !errors.As(err, &pg) || pg.Code != "55P03" {
			t.Fatal("publication lock not held")
		}
		f.group()["subpageConfigUuid"] = primary
	}
	check(true, "restored")
	check(false, "linked")
	check(true, "linked")
	if f.writes != 2 {
		t.Fatal("not idempotent")
	}
	f.onPatch = nil
	f.group()["subpageConfigUuid"] = nil
	f.beforeGroups = func(int) { exec("DELETE FROM franchise_claims WHERE resource=$1", "host:"+live.Domain) }
	check(true, "changed")
}
