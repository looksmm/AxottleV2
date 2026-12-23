package franchise

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
)

func TestCabinetLimits(t *testing.T) {
	now := time.Now()
	main := account{ID: 1, Status: "ACTIVE", ExpireAt: now.Add(time.Hour), HWIDDeviceLimit: 3, ActiveInternalSquads: []Option{{ID: primary}}}
	other := main
	other.ID = 2
	other.TrafficLimitBytes = 15 * gib
	v := snapshot{Keys: map[string]account{"main": main, "wl": other}}
	p := Plan{Days: 30, Squads: []string{primary}, Extra: []string{wl}, Devices: 3, ExtraGB: 15}
	invalid := func(q purchase, want error) {
		t.Helper()
		if _, e := allocate(v, p, q, now); !errors.Is(e, want) {
			t.Fatalf("expected %v, got %v", want, e)
		}
	}
	invalid(purchase{Kind: seats, Seats: 13, Max: 15}, errSeats)
	v.Keys["wl"] = account{}
	first, err := allocate(v, p, purchase{Kind: traffic, GB: 5}, now)
	if err != nil || len(first.Keys) != 1 || first.Keys["wl"].After.Limit != 5*gib || !first.Keys["wl"].After.Until.Equal(main.ExpireAt) || first.Keys["wl"].After.Devices != main.HWIDDeviceLimit {
		t.Fatal("first pack", err)
	}
	noExtra := p
	noExtra.Extra = nil
	if _, e := allocate(v, noExtra, purchase{Kind: traffic, GB: 5}, now); !errors.Is(e, errQuota) {
		t.Fatal("missing destination")
	}
	other.Status = "DISABLED"
	v.Keys["wl"] = other
	invalid(purchase{Kind: renew}, errInactive)
	other.Status = "ACTIVE"
	other.TrafficLimitStrategy = "MONTH"
	v.Keys["wl"] = other
	invalid(purchase{Kind: renew}, errQuota)
	other.TrafficLimitStrategy = "NO_RESET"
	other.ExpireAt = now.AddDate(0, 0, 50)
	v.Keys["wl"] = other
	goal, e := allocate(v, p, purchase{Kind: renew}, now)
	if e != nil || !goal.Keys["wl"].After.Until.Equal(other.ExpireAt) {
		t.Fatal("shortened other key", e)
	}
}
func testCabinetLinkPromo(t *testing.T, s Service, o owner, a account) {
	ctx := t.Context()
	c := o.Live
	save := func(live Config) {
		t.Helper()
		if _, err := s.DB.ExecContext(ctx, "UPDATE franchise_services SET live=$1 WHERE id=$2", Encode(live), o.Service); err != nil {
			t.Fatal(err)
		}
	}
	// A link can be forwarded. Its price must not reveal a personal offer
	// even when that offer is better than the public code.
	c.Business.Personal = []PersonalDiscount{{Chat: "45", Until: "2099-12-31", Percent: 15}}
	save(c)
	defer save(o.Live)
	share, err := s.share(ctx, o, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.share(ctx, o, true)
	gift := strings.Split(share.(obj)["URL"].(string), "#gift=")[1]
	previous := billingHTTP
	defer func() { billingHTTP = previous }()
	for _, q := range []accountRequest{{Access: keyProof(c.Domain, a)}, {Gift: gift}} {
		post := func(action string, status int, dst any) {
			t.Helper()
			q.Action = action
			r := httptest.NewRequestWithContext(ctx, "POST", "/", bytes.NewReader(Encode(q)))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", "https://"+c.Domain)
			w := httptest.NewRecorder()
			s.cabinetAPI(w, r, c.Domain, c.External)
			if w.Code != status || len(w.Result().Cookies()) != 0 {
				t.Fatalf("%s without cookie (gift=%t): HTTP %d", action, q.Gift != "", w.Code)
			}
			if dst != nil {
				if err := json.Unmarshal(w.Body.Bytes(), dst); err != nil {
					t.Fatal(err)
				}
			}
		}
		var view struct {
			Guest bool
			Site  site
			Trial any
		}
		post("state", 200, &view)
		if !view.Guest || !view.Site.Promos || view.Trial != nil {
			t.Error("expected guest checkout with promo field and no trial")
		}
		calls := 0
		billingHTTP = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Method != "POST" || r.URL.Path != "/api/v1/bill/create" || r.FormValue("amount") != "179.10" {
				t.Error("unexpected invoice request")
			}
			return response(`{"success":true,"bill_id":"promo1","link_page_url":"https://cardlink.link/pay"}`)
		})}
		var result checkout
		q.Selection = selection{Kind: renew, Product: c.Plans[0].Product, Request: uid(), Revision: o.Epoch, Provider: "cardlink"}
		post("quote", 200, &result)
		if result.Amount != 19900 {
			t.Fatal("personal discount leaked to guest")
		}
		q.Selection.Promo = "unknown"
		post("quote", 400, nil)
		q.Selection.Promo = "summer"
		post("quote", 200, &result)
		if result.Amount != 17910 || result.Status != "quote" || calls != 0 {
			t.Fatal("wrong promo quote", result)
		}
		q.Selection.Amount = result.Amount - 1
		post("invoice", 409, nil)
		q.Selection.Amount = result.Amount
		post("invoice", 200, &result)
		var reserved bool
		err := s.DB.QueryRowContext(ctx, `SELECT o.chat=45 AND o.amount=17910 AND x.used_promo AND x.promo_code='SUMMER'
 AND x.gross=19900 AND x.discount=1990 AND x.share=1990 FROM franchise_orders o
 JOIN franchise_splits x ON x.order_id=o.id WHERE o.service=$1 AND o.id=$2`, o.Service, result.Order).Scan(&reserved)
		if err != nil || !reserved || result.Status != "invoiced" || result.Amount != 17910 || calls != 1 {
			t.Fatal("wrong reservation for link payment", err, result)
		}
		if _, err := s.DB.ExecContext(ctx, "DELETE FROM franchise_orders WHERE id=$1", result.Order); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCabinetOwnerAndDelivery(t *testing.T) {
	dsn := os.Getenv("TEST_FRANCHISE_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated database")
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
	db.SetMaxOpenConns(12)
	vault, e := secretstore.New(db, strings.Repeat("x", 36))
	must(e)
	pid, id := uid(), uid()
	host := "a" + id + ".example"
	var mu sync.Mutex
	start := time.Now().UTC().Truncate(time.Millisecond).AddDate(0, 0, 30)
	a := account{ID: 11, Username: userName(id, 45, "main"), TelegramID: 45, ShortUUID: "shortmain", Status: "ACTIVE", ExternalSquadUUID: external, HWIDDeviceLimit: 3, ExpireAt: start, ActiveInternalSquads: []Option{{ID: primary}}}
	b := a
	b.ID = 12
	b.Username = userName(id, 45, "wl")
	b.ShortUUID = "shortwl"
	b.ActiveInternalSquads = []Option{{ID: wl}}
	b.TrafficLimitBytes = 15 * gib
	b.UserTraffic = &trafficUsage{UsedTrafficBytes: 6 * gib}
	users := map[int64]*account{11: &a, 12: &b}
	writes := map[int64]int{}
	failSecond := false
	devicePresent := true
	rotations := 0
	remoteAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		respond := func(v any) { json.NewEncoder(w).Encode(obj{"response": v}) }
		switch r.URL.Path {
		case "/api/internal-squads":
			respond(obj{"internalSquads": []Option{{ID: primary}, {ID: wl}}})
		case "/api/external-squads":
			respond(obj{"externalSquads": []Option{{ID: external}}})
		case "/api/users/by-short-uuid/shortmain", "/api/users/by-username/" + a.Username:
			respond(a)
		case "/api/users/by-username/" + b.Username:
			respond(b)
		case "/api/hwid/devices/11":
			if devicePresent {
				respond(obj{"total": 1, "devices": []obj{{"userId": 11, "deviceModel": "Планшет", "hwid": "hidden-device"}}})
			} else {
				respond(obj{"total": 0, "devices": []obj{}})
			}
		case "/api/hwid/devices/delete":
			var item hwRecord
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&item) != nil || item.UserID != 11 || item.HWID != "hidden-device" || !devicePresent {
				t.Error("wrong removal")
			}
			devicePresent = false
			respond(obj{})
		case "/api/users/11/actions/revoke":
			var opts obj
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&opts) != nil || opts["revokeOnlyPasswords"] != false {
				t.Error("wrong revoke")
			}
			rotations++
			a.ShortUUID = "replacedkey"
			respond(a)
		case "/api/users":
			var patch struct {
				ID                int64
				TrafficLimitBytes *int64
				HWIDDeviceLimit   *int
				ExpireAt          *time.Time
			}
			if r.Method != "PATCH" || json.NewDecoder(r.Body).Decode(&patch) != nil || users[patch.ID] == nil {
				t.Error("wrong mutation")
				w.WriteHeader(400)
				return
			}
			if failSecond && patch.ID == 12 {
				w.WriteHeader(503)
				return
			}
			user := users[patch.ID]
			writes[patch.ID]++
			if patch.ExpireAt != nil {
				user.ExpireAt = *patch.ExpireAt
			}
			if patch.TrafficLimitBytes != nil {
				user.TrafficLimitBytes = *patch.TrafficLimitBytes
			}
			if patch.HWIDDeviceLimit != nil {
				user.HWIDDeviceLimit = *patch.HWIDDeviceLimit
			}
			respond(*user)
		default:
			t.Errorf("unexpected remote path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer remoteAPI.Close()
	s := Service{DB: db, Billing: make(chan struct{}, 1), Vault: vault, Resolve: func(context.Context, string, string) (string, string, string, error) {
		return "rw", remoteAPI.URL, "fixture", nil
	}}
	must(s.Init(ctx))
	run := func(query string, args ...any) { t.Helper(); _, e := db.ExecContext(ctx, query, args...); must(e) }
	run("INSERT INTO projects(id,name) VALUES($1,$1)", pid)
	defer func() {
		run("DELETE FROM franchise_payouts WHERE service=$1", id)
		run("DELETE FROM franchise_services WHERE project_id=$1", pid)
		run("DELETE FROM projects WHERE id=$1", pid)
		vault.Delete(context.Background(), merchantKey(id, "cardlink"))
	}()
	rate := 2000
	p := Plan{Product: "month", Name: "Стандарт", Kopecks: 19900, Days: 30, Devices: 3, ExtraGB: 15, Squads: []string{primary}, Extra: []string{wl}, PartnerRate: &rate, Description: "Описание тарифа"}
	c := Config{Name: "Проверка", Connection: "rw", External: external, Domain: host, Support: "https://support.example", Plans: []Plan{p}, Business: Business{Theme: "orbit", Partner: "45", Rate: 5000, Hold: 7, MaxDiscount: 15, PromoUses: 10, Budget: 20000}, Cabinet: &Cabinet{Enabled: true, ExtraName: "Мобильная сеть", MaxDevices: 15, SeatPrice: 5000, Packs: []TrafficPack{{20, 7900}}}, Screens: map[string]Screen{"help": {Text: "Help", Buttons: []Button{{Action: "support", Label: "Поддержка"}}}}}
	run("INSERT INTO franchise_services(id,project_id,revision,draft,live,published,running,username) VALUES($1,$2,1,$3,$3,1,true,'testbot')", id, pid, Encode(c))
	run("INSERT INTO franchise_claims(resource,service) VALUES ($1,$2),($3,$2)", "host:"+host, id, "external:"+external)
	t.Run("banner revision", func(t *testing.T) {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 24, 24)), nil); err != nil {
			t.Fatal(err)
		}
		put := func(rev string) (string, error) { return s.SaveBanner(ctx, pid, id, rev, bytes.NewReader(b.Bytes())) }
		if _, err := put("0"); err != ErrConflict {
			t.Fatal("stale revision uploaded", err)
		}
		url, err := put("1")
		if err != nil || !strings.HasPrefix(url, "https://"+host+bannerPath) {
			t.Fatal("banner upload", err)
		}
		other, err := put("1")
		if err != nil || url != other {
			t.Fatal("duplicate upload", err)
		}
		run("UPDATE franchise_services SET live=NULL,published=NULL,running=false WHERE id=$1", id)
		if _, err := put("1"); err != nil {
			t.Fatal("claimed draft", err)
		}
		run("UPDATE franchise_services SET live=draft,published=1,running=true WHERE id=$1", id)
		checkArtwork(t, s, pid, id, host, url, c)
	})
	testEdge(t, s, id, host)
	run("INSERT INTO franchise_clients(service,chat) VALUES($1,45),($1,46)", id)
	run("INSERT INTO franchise_access(service,chat,slot,remote_id,expires) VALUES($1,45,'main',11,$2),($1,45,'wl',12,$2)", id, start)
	card, e := s.accountReply(ctx, pid, id, 45, c)
	must(e)
	if !strings.Contains(card.Text, "shortmain") || !strings.Contains(card.Text, "shortwl") || !strings.Contains(card.Text, "Мобильная сеть") || !strings.Contains(string(Encode(card.Rows)), "shortmain#renew") {
		t.Fatal("incomplete account card")
	}
	run("UPDATE franchise_access SET expires=now()-interval '1 day' WHERE service=$1", id)
	expired, e := s.accountReply(ctx, pid, id, 45, c)
	must(e)
	if !strings.Contains(string(Encode(card.Rows)), "devices:main") || !strings.Contains(string(Encode(card.Rows)), "reissue:wl") {
		t.Fatal("missing device controls")
	}
	if strings.Contains(expired.Text, "shortmain") || !strings.Contains(expired.Text, "истёк") || !strings.Contains(string(Encode(expired.Rows)), "shortmain#renew") {
		t.Fatal("expired subscription")
	}
	run("UPDATE franchise_access SET expires=$2 WHERE service=$1", id, start)
	key := uid()
	must(vault.Put(ctx, merchantKey(id, "cardlink"), "franchise_billing", []byte(key), nil))
	run("INSERT INTO franchise_merchants(service,provider,shop,token_digest,enabled) VALUES($1,'cardlink',$2,$3,true)", id, id, hash(key))
	run("INSERT INTO franchise_promos(service,beneficiary,code,percent) VALUES($1,45,'SUMMER',10)", id)
	tx, e := db.BeginTx(ctx, nil)
	must(e)
	defer tx.Rollback()
	bot := func(msg string) reply {
		var u update
		must(json.Unmarshal(Encode(obj{"message": obj{"from": obj{"id": 45}, "chat": obj{"id": 45, "type": "private"}, "text": msg}}), &u))
		m, e := s.process(ctx, tx, id, "testbot", c, u)
		must(e)
		return m
	}
	if strings.Contains(string(Encode(bot("help"))), "Кабинет партнёра") || !strings.Contains(string(Encode(bot("/start"))), "Кабинет партнёра") {
		t.Error("partner navigation")
	}
	if !bot("/start account").Account {
		t.Fatal("missing account deeplink")
	}
	code := strings.Split(bot("/start cabinet").Text, "\n\n")[1]
	must(tx.Commit())
	o, e := s.identify(ctx, host, external)
	must(e)
	if _, e = s.identify(ctx, host, wl); e == nil {
		t.Fatal("wrong squad")
	}
	var browserURL string
	if os.Getenv("AXOTTLE_NATIVE_FRANCHISES") == "1" {
		store := httptest.NewServer(http.HandlerFunc(s.Store))
		defer store.Close()
		g := gate{api: remote{remoteAPI.URL + "/api", "fixture"}, store: store.URL, domains: map[string]string{host: external}, page: http.NotFoundHandler()}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Host = host
			if !Asset(w, r) {
				g.ServeHTTP(w, r)
			}
		}))
		defer server.Close()
		browserURL = server.URL
		run("DELETE FROM franchise_access WHERE service=$1 AND slot='wl'", id)
		if out, err := exec.CommandContext(ctx, "node", "cabinet_browser.cjs", server.URL, host, code, "single").CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		run("INSERT INTO franchise_access(service,chat,slot,remote_id,expires) VALUES($1,45,'wl',12,$2)", id, start)
		if out, err := exec.CommandContext(ctx, "node", "cabinet_browser.cjs", server.URL, host, code).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		code = uid()[:20]
		run("INSERT INTO franchise_login(service,chat,digest,epoch,expires) VALUES($1,45,$2,1,now()+interval '2 minutes') ON CONFLICT(service,chat) DO UPDATE SET digest=$2", id, hash(strings.ToUpper(code)))
	}
	token, e := s.exchange(ctx, o, code)
	must(e)
	if _, e = s.exchange(ctx, o, code); e == nil {
		t.Fatal("replay")
	}
	must(s.session(ctx, &o, token, "state"))
	if o.Chat != 45 {
		t.Fatal("wrong user")
	}
	t.Run("partner has only subscriber actions on the web", func(t *testing.T) {
		for _, action := range []string{"state", "refresh"} {
			v, err := s.accountAction(ctx, o, accountRequest{Action: action})
			if err != nil {
				t.Fatal(err)
			}
			if _, present := v.(obj)["Partner"]; present {
				t.Errorf("%s exposed partner status", action)
			}
		}
		for _, action := range []string{"partner", "promoAdd", "promoRemove", "promoPause", "promoResume", "promoEdit", "withdraw"} {
			if _, err := s.accountAction(ctx, o, accountRequest{Action: action}); !errors.Is(err, ErrAccess) {
				t.Errorf("web action %s returned %v", action, err)
			}
		}
	})
	t.Run("promo without a session", func(t *testing.T) {
		testCabinetLinkPromo(t, s, o, a)
	})
	t.Run("shared subscription and revoked gift", func(t *testing.T) {
		guest, e := s.identify(ctx, host, external)
		must(e)
		q := accountRequest{Action: "state", Access: keyProof(host, a)}
		if s.authorize(ctx, &guest, "", accountRequest{Action: "state", Access: keyProof("another.example", a)}) == nil {
			t.Fatal("cross-domain key")
		}
		must(s.authorize(ctx, &guest, "", q))
		if e := guest.verifyFunding(snapshot{Keys: map[string]account{"main": a, "wl": b}}, Plan{Squads: []string{primary}}, purchase{Kind: renew}); e != nil {
			t.Fatal("unaffected extra blocked payment", e)
		}
		if !guest.Guest || guest.Chat != 45 || guest.Opened != "main" {
			t.Fatal("wrong guest")
		}
		state, e := s.accountAction(ctx, guest, q)
		must(e)
		if raw := string(Encode(state)); strings.Contains(raw, "shortwl") || !strings.Contains(raw, "shortmain") {
			t.Fatal("guest key exposure")
		}
		for _, action := range []string{"share", "deleteDevice", "revoke", "devices", "trial", "history", "partner", "promoAdd", "promoRemove", "withdraw"} {
			v, _ := s.identify(ctx, host, external)
			if s.authorize(ctx, &v, "", accountRequest{Access: q.Access, Action: action}) == nil {
				t.Fatalf("allowed %s", action)
			}
		}
		tmp, _ := s.identify(ctx, host, external)
		must(s.authorize(ctx, &tmp, token, q))
		if !tmp.Guest || tmp.Chat != 45 || tmp.Session != "" {
			t.Fatal("cookie broadened access")
		}
		q.Action = "devices"
		q.Slot = "wl"
		if s.authorize(ctx, &tmp, token, q) == nil {
			t.Fatal("other slot accessible")
		}
		q.Slot = "main"
		must(s.authorize(ctx, &tmp, "", q))
		view, e := s.accountAction(ctx, tmp, q)
		must(e)
		raw := string(Encode(view))
		if !strings.Contains(raw, "Планшет") || strings.Contains(raw, "hidden-device") || strings.Contains(raw, "Token") || strings.Contains(raw, "Current") {
			t.Fatal("device view")
		}
		share, e := s.share(ctx, o, false)
		must(e)
		gift := accountRequest{Action: "state", Gift: strings.Split(share.(obj)["URL"].(string), "#gift=")[1]}
		tmp, _ = s.identify(ctx, host, external)
		must(s.authorize(ctx, &tmp, token, gift))
		state, e = s.accountAction(ctx, tmp, gift)
		must(e)
		if !tmp.Guest || strings.Contains(string(Encode(state)), "short") {
			t.Fatal("gift exposed key")
		}
		if s.authorize(ctx, &tmp, "", accountRequest{Gift: gift.Gift, Action: "devices", Slot: "main"}) == nil {
			t.Fatal("gift allowed device access")
		}
		_, e = s.share(ctx, o, true)
		must(e)
		if s.authorize(ctx, &tmp, "", gift) == nil {
			t.Fatal("revocation")
		}
	})
	devices, e := s.accountAction(ctx, o, accountRequest{Action: "devices", Slot: "main"})
	must(e)
	if strings.Contains(string(Encode(devices)), "hidden-device") {
		t.Fatal("raw identifier")
	}
	if _, e = s.accountAction(ctx, o, accountRequest{Action: "deleteDevice", Slot: "main", Device: "other"}); !errors.Is(e, ErrAccess) {
		t.Fatal("foreign device")
	}
	old := billingHTTP
	defer func() { billingHTTP = old }()
	calls := 0
	billingHTTP = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return response(fmt.Sprintf(`{"success":"true","bill_id":"%d","link_page_url":"https://cardlink.link/pay"}`, calls))
	})}
	for i, q := range []selection{{Kind: traffic, GB: 20, Amount: 7900}, {Kind: renew, Product: p.Product, Amount: 19900}, {Kind: seats, Seats: 2, Amount: 10000}} {
		q.Request = uid()
		q.Revision = 1
		q.Provider = "cardlink"
		altered := q
		altered.Amount = 100
		if _, e = s.orderCabinet(ctx, o, altered, true); e == nil {
			t.Fatal("accepted wrong amount")
		}
		_, e = s.orderCabinet(ctx, o, q, false)
		must(e)
		x, e := s.orderCabinet(ctx, o, q, true)
		must(e)
		bill := x.(checkout)
		bills, err := s.history(ctx, o)
		must(err)
		if len(bills) == 0 || bills[0].ID != bill.Order || bills[0].Kind != q.Kind {
			t.Fatal("missing or wrong payment type in history")
		}
		if i == 0 {
			visit, e := s.identify(ctx, host, external)
			must(e)
			must(s.authorize(ctx, &visit, "", accountRequest{Access: keyProof(host, a), Action: "poll", Request: uid()}))
			out, e := s.history(ctx, visit)
			must(e)
			if len(out) != 1 || out[0].URL != bill.URL || out[0].ID == bill.Order {
				t.Fatal("invoice not restored safely")
			}
			gift := visit
			gift.Gift = uid()
			hidden, e := s.history(ctx, gift)
			must(e)
			if len(hidden) != 0 {
				t.Fatal("gift saw account history")
			}
			changed := q
			changed.Request = uid()
			if _, e = s.orderCabinet(ctx, visit, changed, true); !errors.Is(e, errOpenOrder) {
				t.Fatal("duplicate allowed", e)
			}
			if browserURL != "" {
				if output, err := exec.CommandContext(ctx, "node", "cabinet_browser.cjs", browserURL, host, "unused", "invoice").CombinedOutput(); err != nil {
					t.Fatalf("%v %s", err, output)
				}
			}
			run("UPDATE franchise_orders SET checked_at=now()-interval '25 seconds', retry=now()+interval '60 seconds', poll_until=now()+interval '40 seconds' WHERE id=$1", bill.Order)
			for _, leased := range []bool{true, false} {
				if !leased {
					run("UPDATE franchise_orders SET poll_until=NULL WHERE id=$1", bill.Order)
				}
				must(s.requestPaymentCheck(ctx, visit))
				var future bool
				must(db.QueryRowContext(ctx, "SELECT retry>now() FROM franchise_orders WHERE id=$1", bill.Order).Scan(&future))
				if future != leased {
					t.Fatal("bad provider lease")
				}
			}
		}
		y, e := s.orderCabinet(ctx, o, q, true)
		must(e)
		if bill.Order != y.(checkout).Order || calls != i+1 {
			t.Fatal("duplicate")
		}
		run("UPDATE franchise_orders SET status='paid',paid=now(),retry=now(),notice=now() WHERE id=$1", bill.Order)
		more, e := s.next(ctx)
		must(e)
		if !more {
			t.Fatal("missed order")
		}
		if i == 0 {
			mu.Lock()
			if a.TrafficLimitBytes != 0 || b.TrafficLimitBytes != 35*gib || !b.ExpireAt.Equal(start) || writes[11] != 0 {
				t.Fatal("wrong traffic delta", b.TrafficLimitBytes)
			}
			failSecond = true
			mu.Unlock()
		}
		if i == 1 {
			mu.Lock()
			if !a.ExpireAt.After(start) || b.ExpireAt.After(start) {
				t.Fatal("failure not simulated")
			}
			failSecond = false
			mu.Unlock()
			run("UPDATE franchise_orders SET retry=now() WHERE id=$1", bill.Order)
			more, e = s.next(ctx)
			must(e)
			if !more {
				t.Fatal("missed retry")
			}
		}
		var status string
		must(db.QueryRowContext(ctx, "SELECT status FROM franchise_orders WHERE id=$1", bill.Order).Scan(&status))
		if status != "delivered" {
			t.Fatal("not delivered", status)
		}
	}
	mu.Lock()
	if writes[11] != 2 || writes[12] != 3 || a.HWIDDeviceLimit != 5 || b.HWIDDeviceLimit != 5 || !a.ExpireAt.Equal(start.AddDate(0, 0, 30)) || !b.ExpireAt.Equal(a.ExpireAt) || b.TrafficLimitBytes-b.UserTraffic.UsedTrafficBytes != 44*gib {
		t.Error("unexpected final rights", writes)
	}
	mu.Unlock()
	bills, e := s.history(ctx, o)
	must(e)
	if len(bills) != 3 {
		t.Fatal("history")
	}
	t.Run("cancel", func(t *testing.T) { testCancellation(t, ctx, s, o, token, a, browserURL) })
	t.Run("private bot device controls and revocation", func(t *testing.T) {
		callback := func(from int64, chatType, action string) reply {
			t.Helper()
			tx, e := db.BeginTx(ctx, nil)
			if e != nil {
				t.Fatal(e)
			}
			defer tx.Rollback()
			var event update
			if e := json.Unmarshal(Encode(obj{"callback_query": obj{"id": "cb", "from": obj{"id": from}, "data": action, "message": obj{"message_id": 51, "chat": obj{"id": 45, "type": chatType}}}}), &event); e != nil {
				t.Fatal(e)
			}
			msg, e := s.process(ctx, tx, id, "testbot", c, event)
			if e != nil {
				t.Fatal(e)
			}
			return msg
		}
		click := func(action string) reply {
			t.Helper()
			msg := callback(45, "private", action)
			if msg.Manage != action || strings.Contains(string(Encode(msg)), "hidden-device") {
				t.Fatal("invalid device callback")
			}
			out, e := s.deviceReply(ctx, pid, id, 1, 45, c, msg.Manage)
			if e != nil {
				t.Fatal(e)
			}
			if strings.Contains(string(Encode(out)), "hidden-device") {
				t.Fatal("exposed HWID")
			}
			for _, row := range out.Rows {
				for _, button := range row {
					if raw, _ := button["callback_data"].(string); len(raw) > 64 {
						t.Fatal("oversized callback")
					}
				}
			}
			return out
		}
		first := func(menu reply) string { t.Helper(); return menu.Rows[0][0]["callback_data"].(string) }
		if callback(46, "private", "devices:main").Manage != "" || callback(45, "group", "reissue:main").Manage != "" {
			t.Fatal("non-owner")
		}
		listing := click("devices:main")
		if !strings.Contains(string(Encode(listing)), "Планшет") {
			t.Fatal("missing device")
		}
		cancel := first(click(first(listing)))
		click("devices:main")
		if !strings.Contains(click(cancel).Text, "устарела") {
			t.Fatal("canceled action")
		}
		confirm := first(click(first(listing)))
		if _, e := s.deviceReply(ctx, pid, id, 1, 46, c, confirm); e == nil {
			t.Fatal("other chat")
		}
		if !strings.Contains(click(strings.Replace(confirm, "main", "wl", 1)).Text, "устарела") {
			t.Fatal("wrong subscription")
		}
		if !strings.Contains(click(confirm).Text, "удалено") || !strings.Contains(click(confirm).Text, "устарела") {
			t.Fatal("device confirmation or replay")
		}
		if !strings.Contains(click("devices:main").Text, "Пока нет") {
			t.Fatal("device still present")
		}
		rotate := first(click("reissue:main"))
		run("UPDATE franchise_key_confirmations SET expires=now()-interval '1 minute' WHERE service=$1", id)
		if !strings.Contains(click(rotate).Text, "устарела") {
			t.Fatal("expired challenge")
		}
		rotate = first(click("reissue:main"))
		old := keyProof(host, a)
		if !strings.Contains(click(rotate).Text, "replacedkey") || !strings.Contains(click(rotate).Text, "устарела") {
			t.Fatal("rotation or replay")
		}
		if rotations != 1 || b.ShortUUID != "shortwl" {
			t.Fatal("wrong key changed")
		}
		for _, act := range []string{"state", "invoice", "devices", "poll"} {
			account, _ := s.identify(ctx, host, external)
			if s.authorize(ctx, &account, token, accountRequest{Action: act, Slot: "main", Access: old}) == nil {
				t.Fatal("old subscription still valid")
			}
		}
		current, _ := s.identify(ctx, host, external)
		if e := s.authorize(ctx, &current, "", accountRequest{Action: "state", Access: keyProof(host, a)}); e != nil {
			t.Fatal(e)
		}
	})
	_, e = s.accountAction(ctx, o, accountRequest{Action: "logoutAll"})
	must(e)
	if e = s.session(ctx, &o, token, "state"); e == nil {
		t.Fatal("session still live")
	}
}

func TestRenewalFromSingleTrialKey(t *testing.T) {
	for _, q := range []purchase{{Kind: renew, Max: 15}, {Kind: traffic, GB: 1}} {
		t.Run(fmt.Sprint(q.Kind), func(t *testing.T) { checkFirstKey(t, q) })
	}
}
func checkFirstKey(t *testing.T, q purchase) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	main := account{ID: 1, Status: "ACTIVE", HWIDDeviceLimit: 3, ExpireAt: now.AddDate(0, 0, 1000), ActiveInternalSquads: []Option{{ID: primary}}}
	p := Plan{Days: 30, Devices: 3, Squads: []string{primary}, Extra: []string{wl}, ExtraGB: 1}

	o := order{Service: uid(), Chat: 51, Live: Config{External: external, Domain: "test.example"}, Purchase: &q}
	goal, e := allocate(snapshot{Keys: map[string]account{"main": main}}, p, q, now)
	if e != nil {
		t.Fatal(e)
	}
	end := main.ExpireAt.AddDate(0, 0, 30)
	if q.Kind == traffic {
		if len(goal.Keys) != 1 || !goal.Keys["wl"].After.Until.Equal(main.ExpireAt) {
			t.Fatal("pack must preserve expiry")
		}
	} else if !goal.Keys["main"].After.Until.Equal(end) || !goal.Keys["wl"].After.Until.Equal(end) || goal.Keys["wl"].After.Limit != gib {
		t.Fatal("new key or expiry mismatch")
	}
	var a account
	var writes int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/users" {
			writes++
			var input struct {
				*account
				ActiveInternalSquads []string `json:"activeInternalSquads"`
			}
			input.account = &a
			if json.NewDecoder(r.Body).Decode(&input) != nil || len(input.ActiveInternalSquads) != 1 || input.ActiveInternalSquads[0] != wl || a.TrafficLimitStrategy != "NO_RESET" || a.HWIDDeviceLimit != 3 || a.TelegramID != o.Chat {
				t.Error("wrong new user")
			}
			a.ID = 2
			a.ShortUUID = "newkey"
			a.ActiveInternalSquads = []Option{{ID: wl}}
			w.WriteHeader(503) // Commit succeeded but the caller lost the response.
			return
		}
		if r.Method != "GET" || r.URL.Path != "/users/by-username/"+userName(o.Service, o.Chat, "wl") {
			t.Error("incorrect request")
			w.WriteHeader(400)
			return
		}
		if a.ID == 0 {
			w.WriteHeader(404)
			io.WriteString(w, `{"errorCode":"A063"}`)
			return
		}
		json.NewEncoder(w).Encode(obj{"response": a})
	}))
	defer srv.Close()
	for range 2 {
		res, err := (remote{base: srv.URL}).applyKey(t.Context(), o, "wl", goal.Keys["wl"])
		if err != nil || res.ID != 2 {
			t.Fatal("second key", err)
		}
	}
	srv.Close()
	if writes != 1 {
		t.Errorf("created %d times", writes)
	}
}
