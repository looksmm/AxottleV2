package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
)

func TestPurge(t *testing.T) {
	dsn := os.Getenv("TEST_FRANCHISE_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated engine schema")
	}
	ctx := t.Context()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	db, e := sql.Open("pgx", dsn)
	must(e)
	defer db.Close()
	exec := func(q string, args ...any) { t.Helper(); _, e := db.ExecContext(ctx, q, args...); must(e) }
	pid, id := uid(), uid()
	cfg := Config{Name: "Delete test", Connection: "rw", External: external, Domain: "release.example.org"}
	exec("INSERT INTO projects(id,name) VALUES($1,$2)", pid, "test-"+pid[:8])
	defer exec("DELETE FROM projects WHERE id=$1", pid)
	vault, e := secretstore.New(db, strings.Repeat("x", 36))
	must(e)
	key := botKey(id)
	must(vault.Put(ctx, key, "franchise_telegram", []byte("123456789:"+strings.Repeat("x", 35)), nil))
	defer exec("DELETE FROM secrets WHERE id=$1", key)
	name := "FR_" + hash(id + "/rw")[:14]
	var mu sync.Mutex
	user, group, page := true, true, true
	wrong, blocked, shared := true, true, true
	var deletes []string
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		response := func(v any) { json.NewEncoder(w).Encode(obj{"response": v}) }
		if r.Method == "DELETE" {
			deletes = append(deletes, r.URL.Path)
			switch r.URL.Path {
			case "/api/users/71":
				if wrong {
					t.Error("wrong account")
				}
				user = false
			case "/api/external-squads/" + external:
				if user || shared {
					t.Error("squad not isolated")
				}
				group = false
			case "/api/subscription-page-configs/" + primary:
				if group {
					t.Error("page still bound")
				}
				if blocked {
					w.WriteHeader(503)
					return
				}
				page = false
			default:
				t.Errorf("foreign deletion %s", r.URL.Path)
			}
			w.WriteHeader(204)
			return
		}
		switch r.URL.Path {
		case "/api/users/by-username/" + userName(id, 17, "main"), "/api/users/71":
			if !user {
				w.WriteHeader(404)
				code := "A063"
				if r.URL.Path == "/api/users/71" {
					code = "A025"
				}
				json.NewEncoder(w).Encode(obj{"errorCode": code})
				return
			}
			userID := int64(71)
			if wrong {
				userID++
			}
			response(account{ID: userID, Username: userName(id, 17, "main"), TelegramID: 17, ExternalSquadUUID: external, ShortUUID: "abc"})
		case "/api/external-squads":
			list := []obj{}
			if group {
				count := 0
				if user {
					count++
				}
				list = append(list, obj{"uuid": external, "name": name, "subpageConfigUuid": primary, "info": obj{"membersCount": count}})
			}
			if shared {
				list = append(list, obj{"uuid": wl, "name": "Other", "subpageConfigUuid": primary, "info": obj{"membersCount": 0}})
			}
			response(obj{"total": len(list), "externalSquads": list})
		case "/api/subscription-page-configs":
			list := []Option{{ID: wl, Name: "Default"}}
			if page {
				list = append(list, Option{ID: primary, Name: name})
			}
			response(obj{"total": len(list), "configs": list})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer h.Close()
	s := Service{DB: db, Vault: vault, Resolve: func(context.Context, string, string) (string, string, string, error) {
		return "rw", h.URL, "token", nil
	}}
	must(s.Init(ctx))
	m, dns := setupDomains(t, pid, "rw")
	must(s.bindDomain(ctx, pid, id, cfg))
	exec("INSERT INTO franchise_services(id,project_id,revision,draft,live,published,running,bot_id) VALUES($1,$2,7,$3,$3,5,true,123456789)", id, pid, Encode(cfg))
	exec("INSERT INTO franchise_setup VALUES($1,'rw',$2,$3)", id, primary, external)
	exec("INSERT INTO franchise_history(service,revision,actor,config,action) VALUES($1,7,'admin',$2,'save')", id, Encode(cfg))
	exec("INSERT INTO franchise_claims(resource,service) VALUES($1,$3),($2,$3)", "external:"+external, "host:"+cfg.Domain, id)
	exec("INSERT INTO franchise_clients(service,chat) VALUES($1,17)", id)
	exec("INSERT INTO franchise_access VALUES($1,17,'main',71,now()+interval '1 day')", id)
	exec("INSERT INTO franchise_events(service,update_id) VALUES($1,3)", id)
	exec("INSERT INTO franchise_replies(service,update_id,epoch,payload) VALUES($1,3,5,'{}')", id)
	exec("INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status) VALUES($1,$1,17,'{}',25,'XTR','verify')", id)
	s.remember(ctx, id, "test", photoSize{File: "cached"})
	in := DeleteInput{Project: pid, ID: id, Revision: 7, Name: cfg.Name}
	if _, e = s.Delete(ctx, "other", in, false); e != ErrAccess {
		t.Fatal("cross project")
	}
	if _, e = s.Delete(ctx, pid, in, false); e != errPayment {
		t.Fatal("unfinished payment", e)
	}
	exec("UPDATE franchise_orders SET status='delivered' WHERE service=$1", id)
	view, e := s.Delete(ctx, pid, in, false)
	must(e)
	if view.Pages != 0 || view.Squads != 0 || len(view.Preserved) == 0 {
		t.Fatal("shared page", view)
	}
	mu.Lock()
	shared = false
	mu.Unlock()
	in.Digest = view.Digest
	if _, e = s.Delete(ctx, pid, in, true); e != ErrConflict {
		t.Fatal("changed plan", e)
	}
	view, e = s.Delete(ctx, pid, in, false)
	must(e)
	if view.Active != 1 || view.Pages != 1 || view.Squads != 1 || view.Orders != 1 || view.Photos != 1 || len(view.DNS) != 1 || len(view.Hosts) != 1 {
		t.Fatal(view)
	}
	in.Digest = view.Digest
	if _, e = s.Delete(ctx, pid, in, true); e != errConfirm {
		t.Fatal("missing confirmation")
	}
	in.Disconnect = true
	bad := in
	bad.Name = "foreign"
	if _, e = s.Delete(ctx, pid, bad, true); e != errConfirm {
		t.Fatal("bad name")
	}
	bad = in
	bad.Revision = 6
	if _, e = s.Delete(ctx, pid, bad, true); e != ErrConflict {
		t.Fatal("stale revision")
	}
	if len(deletes) > 0 || len(dns) != 1 {
		t.Fatal("changed by preview")
	}
	_, e = s.Delete(ctx, pid, in, true)
	must(e)
	if _, e = s.Change(ctx, pid, "admin", "save", Change{Project: pid, ID: id, Revision: 7, Draft: cfg}); e != ErrConflict {
		t.Fatal("edited during removal")
	}
	if _, e = s.Delete(ctx, pid, in, true); e != ErrConflict {
		t.Fatal("duplicate job")
	}
	if !s.purgeNext(ctx) || s.purgeNext(ctx) || len(deletes) != 0 {
		t.Fatal("wrong owner was deleted")
	}
	mu.Lock()
	wrong = false
	mu.Unlock()
	_, e = s.Delete(ctx, pid, in, true)
	must(e)
	if !s.purgeNext(ctx) || !s.purgeNext(ctx) || s.purgeNext(ctx) {
		t.Fatal("expected page deletion to pause")
	}
	if _, _, e = vault.Get(ctx, key); e != nil {
		t.Fatal("secret lost on failure")
	}
	mu.Lock()
	blocked = false
	mu.Unlock()
	_, e = s.Delete(ctx, pid, in, true)
	must(e)
	must(s.Init(ctx))
	for i := 0; i < 6 && s.purgeNext(ctx); i++ {
	}
	if got := strings.Join(deletes, ","); got != "/api/users/71,/api/external-squads/"+external+",/api/subscription-page-configs/"+primary+",/api/subscription-page-configs/"+primary {
		t.Fatal(got)
	}
	if entries, e := readRoutes(m.Registry); e != nil || len(entries) != 0 || len(dns) != 0 {
		t.Fatal("registry", entries, e)
	}
	if _, _, e = vault.Get(ctx, key); e == nil {
		t.Fatal("token remains")
	}
	for _, table := range strings.Fields("services claims setup history events clients orders access photos replies") {
		field := "service"
		if table == "services" {
			field = "id"
		}
		var n int
		must(db.QueryRowContext(ctx, "SELECT count(*) FROM franchise_"+table+" WHERE "+field+"=$1", id).Scan(&n))
		if n != 0 {
			t.Error("remaining", table, n)
		}
	}
}
