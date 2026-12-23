package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2-sdk/botpoll"
)

const primary = "3401aabc-8124-4a56-847a-017b036aa234"
const wl = "6401aabc-8124-4a56-847a-017b036aa234"
const external = "8401aabc-8124-4a56-847a-017b036aa234"

func TestStoreAndWorker(t *testing.T) {
	dsn := os.Getenv("TEST_FRANCHISE_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated engine schema")
	}
	db, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	ctx := t.Context()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	exec := func(q string, args ...any) { _, e := db.ExecContext(ctx, q, args...); must(e) }
	pid := uid()
	node := uid()
	exec("INSERT INTO projects(id,name) VALUES($1,$2)", pid, "test-"+pid[:8])
	defer exec("DELETE FROM projects WHERE id=$1", pid)
	exec("INSERT INTO nodes(id,project_id,ip,name,status,management_mode) VALUES($1,$2,'192.0.2.2','node','active','axottle_managed')", node, pid)
	defer exec("DELETE FROM nodes WHERE id=$1", node)
	exec(`INSERT INTO agents(id,node_id,auth_token_hash,capabilities_json,status,last_heartbeat_at) VALUES($1,$1,'fake','{"can_franchise_bot":true}','online',now())`, node)
	defer exec("DELETE FROM agents WHERE id=$1", node)
	vault, e := secretstore.New(db, strings.Repeat("x", 36))
	must(e)
	var mu sync.Mutex
	users := map[string]account{}
	writes := 0
	var pages, groups []Option
	binding := 0
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		response := func(v any) { json.NewEncoder(w).Encode(obj{"response": v}) }
		switch r.URL.Path {
		case "/api/internal-squads":
			response(obj{"internalSquads": []Option{{ID: primary, Name: "main"}, {ID: wl, Name: "wl"}, {ID: external, Name: "System"}}})
		case "/api/subscription-page-configs":
			if r.Method == "POST" {
				var page Option
				json.NewDecoder(r.Body).Decode(&page)
				page.ID = primary
				pages = append(pages, page)
				response(page)
			} else {
				response(obj{"configs": append([]Option{}, pages...)})
			}
		case "/api/external-squads":
			switch r.Method {
			case "POST":
				var group Option
				json.NewDecoder(r.Body).Decode(&group)
				group.ID = wl
				groups = append(groups, group)
				response(group)
			case "PATCH":
				binding++
				if binding == 1 {
					w.WriteHeader(503)
					return
				}
				var v Option
				json.NewDecoder(r.Body).Decode(&v)
				if v.ID != wl || v.Page != primary {
					t.Error("wrong target")
					return
				}
				groups[0].Page = v.Page
				response(groups[0])
			default:
				response(obj{"externalSquads": append([]Option{{ID: external, Name: "A"}}, groups...)})
			}
		case "/api/users":
			var u struct {
				ID, TelegramID, TrafficLimitBytes int64
				Username, ExternalSquadUUID       string
				ActiveInternalSquads              []string
				HWIDDeviceLimit                   int
				ExpireAt                          time.Time
			}
			if json.NewDecoder(r.Body).Decode(&u) != nil {
				t.Error("body")
				return
			}
			if r.Method == "POST" {
				u.ID = int64(len(users) + 1)
			} else {
				for n, v := range users {
					if u.ID == v.ID {
						u.Username = n
					}
				}
			}
			a := account{ID: u.ID, TelegramID: u.TelegramID, Username: u.Username, ExternalSquadUUID: u.ExternalSquadUUID, ExpireAt: u.ExpireAt, Status: "ACTIVE", TrafficLimitBytes: u.TrafficLimitBytes, HWIDDeviceLimit: u.HWIDDeviceLimit, ShortUUID: "abc", SubscriptionURL: "https://sub.example/abc"}
			for _, g := range u.ActiveInternalSquads {
				a.ActiveInternalSquads = append(a.ActiveInternalSquads, Option{ID: g})
			}
			users[u.Username] = a
			writes++
			w.WriteHeader(503) // accepted, response lost
		default:
			if v, ok := users[strings.TrimPrefix(r.URL.Path, "/api/users/by-username/")]; ok {
				response(v)
			} else {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"errorCode":"A063"}`)
			}
		}
	}))
	defer h.Close()
	s := Service{DB: db, Vault: vault, Resolve: func(context.Context, string, string) (string, string, string, error) { return "rw", h.URL, "test", nil }}
	must(s.Init(ctx))
	must(s.Init(ctx))
	saved := callBot
	defer func() { callBot = saved }()
	var invoice string
	callBot = func(_ context.Context, _, method string, payload, out any) error {
		switch method {
		case "getMe":
			return json.Unmarshal([]byte(`{"id":123456789,"is_bot":true,"username":"TestBot"}`), out)
		case "getWebhookInfo":
			return json.Unmarshal([]byte(`{"url":""}`), out)
		case "sendInvoice":
			invoice = payload.(obj)["payload"].(string)
		case "getStarTransactions":
			return json.Unmarshal(Encode(obj{"transactions": []obj{{"id": "charge", "amount": 30, "source": obj{"user": obj{"id": 17}, "invoice_payload": invoice}}}}), out)
		case "answerPreCheckoutQuery":
			if payload.(obj)["ok"] != true {
				t.Error("checkout rejected")
			}
		}
		return nil
	}
	plan := Plan{Name: "Test", Days: 3, Stars: 30, Devices: 2, Squads: []string{primary}, GB: 3, Extra: []string{wl}, ExtraGB: 2}
	trial := plan
	trial.Stars = 0
	plan.Kopecks = 50000
	cfg := Config{Name: "Franchise", Support: "https://t.me/support", Connection: "rw", Node: node, External: external, Plans: []Plan{plan}, Trial: &trial}
	// A general-purpose agent may advertise bot support on a delivery host.
	exec("UPDATE nodes SET node_type='subscription' WHERE id=$1", node)
	if s.eligible(ctx, pid, node) {
		t.Fatal("delivery node was eligible to publish a bot")
	}
	if _, err := s.Change(ctx, pid, "admin", "save", Change{Project: pid, Draft: cfg}); err == nil || err.Error() != "Нода недоступна в проекте." {
		t.Fatalf("delivery node accepted in a bot draft: %v", err)
	}
	exec("UPDATE nodes SET node_type='worker' WHERE id=$1", node)
	isolated := cfg
	isolated.External = ""
	test, err := s.Change(ctx, pid, "admin", "save", Change{Project: pid, Draft: isolated})
	must(err)
	if _, e = s.Change(ctx, pid, "admin", "bind", Change{ID: test.ID, Project: pid, Revision: test.Revision}); e == nil {
		t.Fatal("empty domain accepted")
	}
	provision := Change{ID: test.ID, Project: pid, Revision: test.Revision}
	if _, err = s.Change(ctx, pid, "admin", "provision", provision); err == nil {
		t.Fatal("unconfirmed binding")
	}
	test, err = s.Change(ctx, pid, "admin", "provision", provision)
	must(err)
	if test.Draft.External != wl || len(pages) != 1 || len(groups) != 1 || groups[0].Page != primary || test.Running {
		t.Fatal("not isolated")
	}
	if _, err = s.Change(ctx, pid, "admin", "provision", provision); err != ErrConflict {
		t.Fatal("stale setup")
	}
	exec("DELETE FROM franchise_services WHERE id=$1", test.ID)
	token := "123456789:" + strings.Repeat("z", 35)
	x, e := s.Change(ctx, pid, "admin", "save", Change{Project: pid, Draft: cfg, Token: token})
	must(e)
	defer exec("DELETE FROM secrets WHERE id=$1", botKey(x.ID))
	if x.Running || strings.Contains(string(Encode(x)), token) {
		t.Fatal("draft")
	}
	if _, e = s.Change(ctx, pid, "admin", "publish", Change{ID: x.ID, Project: pid}); e != ErrConflict {
		t.Fatal("stale", e)
	}
	if _, e = s.Report(ctx, "unrelated", x.ID); e == nil {
		t.Fatal("cross-project report")
	}
	cfg.Domain = "TEAM.Example.Org."
	x, e = s.Change(ctx, pid, "admin", "save", Change{ID: x.ID, Project: pid, Revision: x.Revision, Draft: cfg})
	must(e)
	setupDomains(t, pid, "rw")
	request := Change{ID: x.ID, Project: pid, Revision: x.Revision}
	x, e = s.Change(ctx, pid, "admin", "bind", request)
	must(e)
	if x.Running || x.Published != 0 || !x.Bound || x.Draft.Domain != "team.example.org" || x.Revision != request.Revision {
		t.Fatal("bind changed bot state")
	}
	boundList, err := s.List(ctx, pid)
	must(err)
	if len(boundList) != 1 || !boundList[0].Bound {
		t.Fatal("binding not persisted")
	}
	x, e = s.Change(ctx, pid, "admin", "bind", request)
	must(e)
	x, e = s.Change(ctx, pid, "admin", "publish", Change{ID: x.ID, Project: pid, Revision: x.Revision})
	must(e)
	bad := uid()
	_, e = db.ExecContext(ctx, "INSERT INTO franchise_services(id,project_id,revision,draft,live,published,running) SELECT $1,project_id,revision,draft,live,published,true FROM franchise_services WHERE id=$2", bad, x.ID)
	must(e)
	l, e := s.Lease(ctx, pid, node, "owner")
	must(e)
	if len(l) != 1 || l[0].Token != token {
		t.Fatal("assignment")
	}
	var fault string
	must(db.QueryRowContext(ctx, "SELECT fault FROM franchise_services WHERE id=$1", bad).Scan(&fault))
	if fault == "" {
		t.Error("other bot fault missing")
	}
	_, e = db.ExecContext(ctx, "DELETE FROM franchise_services WHERE id=$1", bad)
	must(e)
	l, e = s.Lease(ctx, pid, node, "other")
	must(e)
	if len(l) > 0 {
		t.Fatal("lease conflict")
	}
	ping := botpoll.Request{ID: x.ID, Epoch: x.Published, Update: json.RawMessage("null"), Fault: "telegram"}
	must(s.Event(ctx, pid, node, "owner", ping))
	list, err := s.List(ctx, pid)
	must(err)
	if len(list) != 1 || list[0].Last == nil || list[0].Fault == "" {
		t.Fatal("missing fault report")
	}
	ping.Fault = ""
	ping.Update = nil
	must(s.Event(ctx, pid, node, "owner", ping))
	list, err = s.List(ctx, pid)
	must(err)
	if len(list) != 1 || list[0].Fault != "" {
		t.Fatal("idle poll did not clear fault")
	}
	if s.Event(ctx, pid, node, "other", ping) != ErrAccess || s.Event(ctx, "different", node, "owner", ping) != ErrAccess {
		t.Fatal("foreign lease")
	}
	event := func(uid int, v obj) {
		t.Helper()
		v["update_id"] = uid
		must(s.Event(ctx, pid, node, "owner", botpoll.Request{ID: x.ID, Epoch: x.Published, Update: Encode(v)}))
	}
	chat := obj{"id": 17, "type": "private"}
	act := func(uid int, k string) {
		event(uid, obj{"callback_query": obj{"id": "cb", "from": chat, "data": k, "message": obj{"chat": chat}}})
	}
	next := func() {
		t.Helper()
		ok, e := s.next(ctx)
		must(e)
		if !ok {
			t.Fatal("no work")
		}
	}
	act(1, "trial")
	act(1, "trial")
	act(2, "trial")
	next()
	next()
	rep, e := s.Report(ctx, pid, x.ID)
	must(e)
	if len(rep.Days) != 90 || rep.Active != 1 || len(rep.Orders) != 1 || rep.Orders[0].Status != "delivered" {
		t.Fatalf("orders=%+v active=%d", rep.Orders, rep.Active)
	}
	var notified bool
	must(db.QueryRowContext(ctx, "SELECT notice IS NOT NULL FROM franchise_orders WHERE service=$1 AND chat=17", x.ID).Scan(&notified))
	if !notified {
		t.Fatal("subscription notice failed despite delivered status")
	}
	mu.Lock()
	for _, slot := range []string{"main", "wl"} {
		name := userName(x.ID, 17, slot)
		a := users[name]
		a.Status = "LIMITED"
		a.UserTraffic = &trafficUsage{UsedTrafficBytes: a.TrafficLimitBytes + gib}
		users[name] = a
	}
	mu.Unlock()
	act(3, "plan:"+hash(string(Encode(plan)))[:16])
	if invoice != "" {
		t.Fatal("issued a new Stars invoice")
	}
	invoice = uid()
	exec(`INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status) VALUES($1,$2,17,$3,30,'XTR','pending')`, invoice, x.ID, Encode(plan))
	pay := obj{"currency": "XTR", "total_amount": 30, "invoice_payload": invoice, "telegram_payment_charge_id": "charge"}
	event(4, obj{"pre_checkout_query": obj{"from": chat, "id": "pc", "currency": "XTR", "total_amount": 30, "invoice_payload": invoice}})
	for i := 5; i < 7; i++ {
		event(i, obj{"message": obj{"from": chat, "chat": chat, "successful_payment": pay}})
	}
	next()
	next()
	next()
	rep, e = s.Report(ctx, pid, x.ID)
	must(e)
	if len(rep.Orders) != 2 || rep.Days[89].Stars != 30 || rep.Orders[0].Status != "delivered" {
		t.Fatalf("report: %+v", rep.Orders)
	}
	mu.Lock()
	if users[userName(x.ID, 17, "main")].TrafficLimitBytes != 7*gib || users[userName(x.ID, 17, "wl")].TrafficLimitBytes != 5*gib {
		t.Error("renewal failed to cover usage and credit both packs")
	}
	if writes != 4 || len(users) != 2 || time.Until(users[userName(x.ID, 17, "main")].ExpireAt) < 143*time.Hour {
		t.Error("unexpected writes or expiry", writes)
	}
	mu.Unlock()
	checkMenus(t, s, x, node, test.ID)
	_, e = s.Change(ctx, pid, "admin", "pause", Change{ID: x.ID, Project: pid, Revision: x.Revision})
	must(e)
	if e = s.Event(ctx, pid, node, "owner", botpoll.Request{ID: x.ID, Epoch: x.Published}); e == nil {
		t.Fatal("paused event")
	}
}
func TestGateway(t *testing.T) {
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(obj{"response": account{ShortUUID: "abc", ExternalSquadUUID: external}})
	}))
	defer h.Close()
	g := gate{api: remote{h.URL, "token"}, domains: map[string]string{"a.example": external, "b.example": primary}, page: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })}
	for path, want := range map[string]int{"a.example/abc": 204, "a.example/abc/xray": 204, "a.example/" + strings.TrimPrefix(challenge, "/"): 200, "b.example/abc": 404, "a.example/wrong": 404, "other.example/abc": 404, "a.example/assets/../abc": 404} {
		r := httptest.NewRequest("GET", "https://"+path, nil)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}
func TestPlanBoundaries(t *testing.T) {
	c := Config{Name: "service", External: external, Plans: []Plan{{Name: "Plan", Days: 30, Stars: 10, Devices: 1, Squads: []string{primary}}}}
	if c.checkAccess(Catalog{External: []Option{{ID: external}}, Internal: []Option{{ID: primary, Name: "System"}}}) == nil {
		t.Fatal("service group")
	}
	c.Plans[0].Extra = []string{primary}
	if c.validate(false) == nil {
		t.Fatal("duplicate squad")
	}
	if userName("foo", 1, "main") == userName("bar", 1, "main") {
		t.Fatal("cross-service identifier")
	}
}
