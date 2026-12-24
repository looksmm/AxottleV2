package franchise

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func cabinetFixture(t *testing.T) (*noticeTest, owner) {
	f := newNoticeTest(t)
	f.live.Cabinet = &Cabinet{Enabled: true, MaxDevices: 10}
	f.live.Business.Theme = "orbit"
	f.live.Plans = []Plan{{Name: "Месяц", Kopecks: 50000, Devices: 3, Squads: []string{primary}, Days: 30}}
	f.exec("UPDATE franchise_services SET live=$1,bot_id=123456,username='fixture_bot'", Encode(f.live))
	f.exec("INSERT INTO franchise_claims(resource,service) VALUES ($1,$3),($2,$3)", "host:"+f.live.Domain, "external:"+external, f.id)
	f.chat(11, "/start")
	o, err := f.identify(f.ctx, f.live.Domain, external)
	f.must(err)
	return f, o
}

func TestSubscriptionWithCabinet(t *testing.T) {
	f, _ := cabinetFixture(t)
	h := httptest.NewServer(http.HandlerFunc(f.Store))
	defer h.Close()
	g := gate{transport: h.Client().Transport, store: h.URL, themes: &themeCache{}}
	a := account{ID: 101, ShortUUID: "issued", Status: "EXPIRED", ExpireAt: time.Now().Add(-time.Hour)}
	page := func() string {
		t.Helper()
		req := httptest.NewRequest("GET", "https://"+f.live.Domain+"/issued", nil)
		req.Header.Set("Accept", "text/html")
		req.Header.Set("User-Agent", "Mozilla/5.0")
		rec := httptest.NewRecorder()
		if !g.branded(rec, req, f.live.Domain, external, a) || rec.Code != 200 {
			t.Fatal(rec.Code)
		}
		return rec.Body.String()
	}
	html := page()
	if !strings.Contains(html, `id="account-data">`) || !strings.Contains(html, "EXPIRED") || strings.Contains(html, "data-access=") || !strings.Contains(html, `"Cabinet":false`) {
		t.Fatal("probe or standalone account entered the cabinet")
	}
	f.access(11, 101, "main", a.ExpireAt)
	if !strings.Contains(page(), `data-access="`+keyProof(f.live.Domain, a)+`"`) {
		t.Fatal("bound key lost guest access")
	}
	f.exec("UPDATE franchise_clients SET banned=true")
	if html := page(); !strings.Contains(html, `id="account-data">`) || !strings.Contains(html, `"Cabinet":false`) {
		t.Fatal("ban should leave the paid subscription readable")
	}
}

func TestArtworkOnBoundDomainChange(t *testing.T) {
	f := newNoticeTest(t)
	f.exec(`UPDATE franchise_services SET draft=jsonb_set(draft,'{Domain}','"next.example"')`)
	save := func(revision, extension string) (string, error) {
		return f.saveImage(f.ctx, f.pid, f.id, revision, []byte(extension), extension)
	}
	if _, err := save("1", ".jpg"); !errors.Is(err, ErrConflict) {
		t.Fatal("unbound draft accepted", err)
	}
	f.exec("INSERT INTO franchise_claims(resource,service) VALUES ('host:next.example',$1)", f.id)
	if _, err := save("0", ".ico"); !errors.Is(err, ErrConflict) {
		t.Fatal("obsolete revision accepted", err)
	}
	for _, ext := range []string{".jpg", ".ico"} {
		url, err := save("1", ext)
		f.must(err)
		if !strings.HasPrefix(url, "https://next.example"+bannerPath) || !strings.HasSuffix(url, ext) {
			t.Fatal(url)
		}
	}
	f.check("SELECT count(*)=2 FROM franchise_banners")
}

func TestBanRevokesCabinetAndShop(t *testing.T) {
	f, o := cabinetFixture(t)
	code := strings.Split(f.chat(11, "/login").Text, "\n\n")[1]
	token, err := f.exchange(f.ctx, o, code)
	f.must(err)
	f.must(f.session(f.ctx, &o, token, "state"))
	f.chat(11, "/start cabinet")
	f.exec("INSERT INTO franchise_gifts(service,chat,digest,epoch,expires) VALUES($1,11,'gift',1,now()+interval '1 hour')", f.id)
	f.exec("INSERT INTO franchise_merchants(service,provider,token_digest,enabled) VALUES($1,'cardlink','fixture',true)", f.id)
	link, err := f.issueLink(f.ctx, f.DB, f.id, 11, f.live, "")
	f.must(err)
	f.exec("INSERT INTO franchise_replies(service,update_id,epoch,payload) VALUES ($1,1,1,$2),($1,2,1,$3)", f.id, Encode(reply{Chat: 11, Manage: "reissue:main"}), Encode(reply{Chat: 12, Account: true}))
	f.audience(AudienceInput{Action: "ban", Chat: 11, Banned: true})
	f.check("SELECT count(*)=1 AND min(update_id)=2 FROM franchise_replies")
	for _, table := range []string{"franchise_gifts", "franchise_login", "franchise_sessions", "franchise_store_sessions"} {
		f.check("SELECT count(*)=0 FROM " + table)
	}
	for _, cmd := range []string{"/login", "/start cabinet"} {
		msg := f.chat(11, cmd)
		if msg.LoginDigest != "" || !strings.Contains(msg.Text, "ограничено") {
			t.Fatal(cmd)
		}
	}
	if _, err = f.checkout(f.ctx, f.live.Domain, external, storeInput{Code: link, Provider: "cardlink"}, true); !errors.Is(err, errSession) {
		t.Fatal(err)
	}
	// Simulate an old stored session without relying on revocation.
	f.exec("INSERT INTO franchise_sessions(service,chat,epoch,digest) VALUES($1,11,1,$2)", f.id, hash(token))
	if f.session(f.ctx, &o, token, "state") == nil || f.session(f.ctx, &o, token, "trial") == nil {
		t.Fatal("banned session accepted")
	}
	if _, err = f.pollOwner(f.ctx, f.live.Domain, external, token); !errors.Is(err, errSession) {
		t.Fatal("poll", err)
	}
	if _, err = f.startTrial(f.ctx, o); !errors.Is(err, errSession) {
		t.Fatal("trial", err)
	}
	if _, err = f.issueLink(f.ctx, f.DB, f.id, 11, f.live, ""); err == nil {
		t.Fatal("issued shop code")
	}
	f.check("SELECT count(*)=0 FROM franchise_orders")
}

func TestWebChannelGate(t *testing.T) {
	f, o := cabinetFixture(t)
	code := strings.Split(f.chat(11, "/login").Text, "\n\n")[1]
	f.exec("INSERT INTO franchise_merchants(service,provider,token_digest,enabled) VALUES($1,'cardlink','fixture',true)", f.id)
	link, err := f.issueLink(f.ctx, f.DB, f.id, 11, f.live, "")
	f.must(err)
	f.exec("INSERT INTO franchise_channel(service,version,mode,channel,handle,title,prompt) VALUES($1,'v1','entry',-1001234567890,'@example','Test','')", f.id)
	state := "left"
	callBot = func(_ context.Context, _, method string, payload, out any) error {
		if method != "getChatMember" {
			t.Fatal(method)
		}
		chat := payload.(obj)["user_id"].(int64)
		status := state
		if chat == 123456 {
			status = "administrator"
		}
		return json.Unmarshal(Encode(obj{"status": status, "user": obj{"id": chat}}), out)
	}
	if f.chat(11, "/start cabinet").LoginDigest != "" {
		t.Fatal("login issued without membership")
	}
	f.check("SELECT pending_action='login' FROM franchise_clients WHERE chat=11")
	if _, err = f.exchange(f.ctx, o, code); !errors.Is(err, errJoinChannel) {
		t.Fatal("exchange", err)
	}
	if _, err = f.checkout(f.ctx, f.live.Domain, external, storeInput{Code: link, Provider: "cardlink"}, true); !errors.Is(err, errJoinChannel) {
		t.Fatal("shop", err)
	}
	state = "member"
	token, err := f.exchange(f.ctx, o, code)
	f.must(err)
	f.must(f.session(f.ctx, &o, token, "state"))
	state = "left"
	q := selection{Kind: renew, Revision: o.Epoch, Product: productID(o.Live.Plans[0]), Request: uid(), Provider: "cardlink"}
	if _, err = f.orderCabinet(f.ctx, o, q, true); !errors.Is(err, errJoinChannel) {
		t.Fatal("invoice", err)
	}
	f.exec("UPDATE franchise_channel SET version='v2',mode='trial'")
	if _, err = f.orderCabinet(f.ctx, o, q, false); err != nil {
		t.Fatal("trial-only blocked a paid quote", err)
	}
	if _, err = f.startTrial(f.ctx, o); !errors.Is(err, errJoinChannel) {
		t.Fatal("missing membership", err)
	}
	state = "unknown"
	if _, err = f.startTrial(f.ctx, o); !errors.Is(err, ErrUnavailable) {
		t.Fatal("unconfirmed membership", err)
	}
	f.check("SELECT fault FROM franchise_channel")
	f.check("SELECT count(*)=0 FROM franchise_orders")
	state = "member"
	permit, err := f.webMembership(f.ctx, f.id, 11, true)
	f.must(err)
	f.exec("UPDATE franchise_channel SET version='v3'")
	tx, err := f.DB.BeginTx(f.ctx, nil)
	f.must(err)
	defer tx.Rollback()
	if permit.current(f.ctx, tx, f.id, 11) {
		t.Fatal("old channel permit accepted")
	}
	f.must(tx.Rollback())
	_, err = f.startTrial(f.ctx, o)
	f.must(err)
	f.check("SELECT count(*)=1 FROM franchise_orders WHERE currency='TRIAL'")
}

func TestCampaignReleasesUnsentRecipient(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.chat(12, "/start")
	f.exec("INSERT INTO franchise_campaigns(id,service,actor,spec,state) VALUES ('m',$1,'owner','[]','running')", f.id)
	f.exec("INSERT INTO franchise_recipients(service,campaign,chat) VALUES ($1,'m',11),($1,'m',12)", f.id)
	if more, err := f.dispatchMail(f.ctx); !more || !errors.Is(err, errMail) {
		t.Fatal(more, err)
	}
	f.check("SELECT state='failed' FROM franchise_recipients WHERE chat=11")
	f.exec("UPDATE franchise_campaigns SET spec=$1", Encode(mailSpec{Text: "test"}))
	f.must(f.Vault.Delete(f.ctx, botKey(f.id)))
	if more, err := f.dispatchMail(f.ctx); !more || err == nil {
		t.Fatal(more, err)
	}
	f.check("SELECT state='pending' AND due>now() FROM franchise_recipients WHERE chat=12")
	f.check("SELECT count(*)=0 FROM franchise_recipients WHERE state IN ('sending','unknown')")
	if len(f.sent) > 0 {
		t.Fatal("unexpected message")
	}
}

func TestCabinetWithoutTrialHasPurchaseButton(t *testing.T) {
	f, _ := cabinetFixture(t)
	f.live.Trial = nil
	for _, buttons := range [][]Button{nil, {{Action: "support", Label: "Помощь"}}, {{Action: "buy"}, {Action: "renew"}}} {
		f.live.Screens = map[string]Screen{"new": {Buttons: buttons}}
		for _, cmd := range []string{"/start", "/start account", "/account", "/buy", "/renew"} {
			msg := f.chat(12, cmd)
			count := 0
			for _, row := range msg.Rows {
				for _, button := range row {
					if button["url"] == "https://"+f.live.Domain+"/#renew" {
						count++
					}
				}
			}
			if count != 1 {
				t.Fatal(cmd, msg.Rows)
			}
		}
	}
	f.check("SELECT count(*)=0 FROM franchise_orders")
}

func TestAudienceExcludesRefundedStars(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.chat(12, "/start")
	f.exec(`INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid,delivered)
 VALUES('ok',$1,11,'{}',25,'XTR','delivered',now(),now()),('refund',$1,12,'{}',50,'XTR','refunded',now(),now())`, f.id)
	var stats []struct{ Stars, Buyers, Converted int }
	f.must(json.Unmarshal(f.audience(AudienceInput{Action: "stats", Filter: audienceFilter{Days: 7}}), &stats))
	if len(stats) != 7 || stats[0].Stars != 25 || stats[0].Buyers != 1 || stats[0].Converted != 1 {
		t.Fatal(stats)
	}
	var result struct{ Total int }
	f.must(json.Unmarshal(f.audience(AudienceInput{Action: "users", Filter: audienceFilter{Group: "paid"}}), &result))
	if result.Total != 1 {
		t.Fatal(result)
	}
}

func TestOpeningDaysAndPaidOrderPriority(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	until := time.Now().UTC().Truncate(time.Millisecond).Add(24 * time.Hour)
	name := f.access(11, 101, "main", until)
	f.exec("INSERT INTO franchise_opening(service,chat,id,cutoff,days) VALUES ($1,11,'opening-client',now(),4)", f.id)
	f.exec("INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid) VALUES ('pay',$1,11,'{}',500,'RUB','paid',now())", f.id)
	if more, err := f.nextReferral(f.ctx); err != nil || more {
		t.Fatal("unstarted award must wait for payment", more, err)
	}
	f.exec("UPDATE franchise_orders SET status='delivered',delivered=now(),notice=now()")
	f.loseRead = true
	if _, err := f.nextReferral(f.ctx); err == nil {
		t.Fatal("unconfirmed bonus")
	}
	f.exec("INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid) VALUES ('next',$1,11,'{}',500,'RUB','paid',now())", f.id)
	if more, err := f.next(f.ctx); err != nil || more {
		t.Fatal("renewal took precedence over saved opening target", more, err)
	}
	f.exec("UPDATE franchise_opening SET retry=now()")
	more, err := f.nextReferral(f.ctx)
	f.must(err)
	if !more || f.patches != 1 || !f.users[name].ExpireAt.Equal(until.AddDate(0, 0, 4)) {
		t.Fatal("opening award duplicated or blocked")
	}
	f.check("SELECT NOT " + awaitingDays + " FROM franchise_orders o WHERE o.id='next'")
}

func TestReversedBonusDoesNotBlockRenewal(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.chat(12, "/start")
	f.exec(`INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid,delivered)
 VALUES('first',$1,12,'{}',500,'RUB','delivered',now(),now()),('next',$1,11,'{}',500,'RUB','paid',now(),NULL)`, f.id)
	f.exec("INSERT INTO franchise_referrals(order_id,service,payer,recipient,percent,days,targets) VALUES('first',$1,12,11,5,3,'{}')", f.id)
	f.check("SELECT " + awaitingDays + " FROM franchise_orders o WHERE o.id='next'")
	f.exec("INSERT INTO franchise_splits(order_id,service,beneficiary,basis_points,gross,discount,share,delay_days) VALUES('first',$1,11,1000,500,0,50,5)", f.id)
	f.exec("INSERT INTO franchise_reversals(order_id,reference,amount,actor) VALUES('first','refund',500,'owner')")
	f.check("SELECT NOT " + awaitingDays + " FROM franchise_orders o WHERE o.id='next'")
}

func TestRenewalQuota(t *testing.T) {
	now := time.Now()
	main := account{ID: 1, Status: "LIMITED", HWIDDeviceLimit: 3, ExpireAt: now.Add(time.Hour), TrafficLimitBytes: 10 * gib, UserTraffic: &trafficUsage{UsedTrafficBytes: 12 * gib}}
	other := main
	other.ID = 2
	other.ActiveInternalSquads = []Option{{ID: wl}}
	other.Status = "ACTIVE"
	other.UserTraffic = &trafficUsage{UsedTrafficBytes: 2 * gib}
	p := Plan{Days: 30, Devices: 3, Squads: []string{primary}, Extra: []string{wl}, GB: 5, ExtraGB: 2}
	v := snapshot{Keys: map[string]account{"main": main, "wl": other}}
	goal, err := allocate(v, p, purchase{Kind: renew}, now)
	if err != nil || goal.Keys["main"].After.Limit != 17*gib || goal.Keys["wl"].After.Limit != 12*gib {
		t.Fatal(goal, err)
	}
	other.Status = "LIMITED"
	other.UserTraffic = &trafficUsage{UsedTrafficBytes: 11 * gib}
	v.Keys["wl"] = other
	goal, err = allocate(v, p, purchase{Kind: traffic, GB: 5}, now)
	if err != nil || goal.Keys["wl"].After.Limit != 16*gib {
		t.Fatal(goal, err)
	}
	if got, err := quotaAfter(main, 0); got != 0 || err != nil {
		t.Fatal("unlimited plan", got, err)
	}
	main.TrafficLimitStrategy = "MONTH"
	if _, err := quotaAfter(main, 1); !errors.Is(err, errQuota) {
		t.Fatal("unexpected reset strategy", err)
	}
	main.TrafficLimitStrategy = "NO_RESET"
	main.TrafficLimitBytes = 100000 * gib
	if _, err := quotaAfter(main, 1); !errors.Is(err, errQuota) {
		t.Fatal("overflow", err)
	}
}

func TestShopRenewalRecoversAbsoluteQuota(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	until := time.Now().UTC().Truncate(time.Millisecond).Add(24 * time.Hour)
	name := f.access(11, 101, "main", until)
	a := f.users[name]
	a.ActiveInternalSquads = []Option{{ID: primary}}
	a.HWIDDeviceLimit = 3
	a.Status = "LIMITED"
	a.TrafficLimitBytes = 10 * gib
	a.UserTraffic = &trafficUsage{UsedTrafficBytes: 11 * gib}
	p := Plan{Days: 30, GB: 5, Devices: 3, Squads: []string{primary}}
	o := order{ID: uid(), Service: f.id, Chat: 11, Plan: p, Live: f.live}
	f.exec("INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid) VALUES ($1,$2,11,$3,500,'RUB','paid',now())", o.ID, f.id, Encode(p))
	writes := 0
	lost := false
	remoteClient = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		switch r.Method {
		case "GET":
			if lost {
				lost = false
				return nil, errRemote
			}
		case "PATCH":
			writes++
			var change struct {
				ID, TrafficLimitBytes int64
				ExpireAt              time.Time
				Status                string
			}
			f.must(json.NewDecoder(r.Body).Decode(&change))
			if change.ID != 101 || change.Status != "ACTIVE" {
				t.Fatal(change)
			}
			if writes == 1 {
				f.check("SELECT target=$1 AND allocation IS NOT NULL FROM franchise_orders", change.ExpireAt)
				a.ExpireAt = change.ExpireAt
				a.TrafficLimitBytes = change.TrafficLimitBytes
				lost = true
				return nil, errRemote
			}
			if writes != 2 || change.TrafficLimitBytes != 0 || !change.ExpireAt.IsZero() {
				t.Fatal("retried quota or expiry", change)
			}
			a.Status = "ACTIVE"
		default:
			t.Fatal(r.Method)
		}
		return response(string(Encode(obj{"response": a})))
	})}
	r := remote{base: "https://rw.invalid/api"}
	if err := f.fulfilPurchase(f.ctx, o, r); !errors.Is(err, errRemote) {
		t.Fatal("accepted uncertain response", err)
	}
	for range 2 {
		f.must(f.fulfilPurchase(f.ctx, o, r))
	}
	if writes != 2 || a.TrafficLimitBytes != 16*gib || !a.ExpireAt.Equal(until.AddDate(0, 0, 30)) {
		t.Fatal("wrong recovery", writes, a)
	}
	// A pre-upgrade order has only the absolute expiry.
	f.exec("UPDATE franchise_orders SET allocation=NULL")
	f.must(f.fulfilPurchase(f.ctx, o, r))
	if writes != 2 {
		t.Fatal("replayed legacy renewal")
	}
}

func TestNoticeInterruptedDelivery(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.exec(`INSERT INTO franchise_notices(service,chat,kind,source,state,attempted,due)
 VALUES ($1,11,'device','stale','sending',now()-interval '10 minutes',now()-interval '9 minutes'),
 ($1,11,'device','live','sending',now(),now()+interval '1 minute')`, f.id)
	f.must(f.settleNotices(f.ctx))
	f.must(f.settleNotices(f.ctx))
	f.check("SELECT state='unknown' FROM franchise_notices WHERE source='stale'")
	f.check("SELECT state='sending' FROM franchise_notices WHERE source='live'")
	f.dispatch(false)
	if len(f.sent) != 0 {
		t.Fatal("interrupted send replayed")
	}
}

func TestDevicePagesAndCancelTargets(t *testing.T) {
	f, _ := cabinetFixture(t)
	f.access(11, 101, "main", time.Now().Add(time.Hour))
	devices := []hwRecord{}
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		devices = append(devices, hwRecord{UserID: 101, HWID: id})
	}
	base := remoteClient.Transport
	remoteClient = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/hwid/devices/101" {
			return response(string(Encode(obj{"response": obj{"total": len(devices), "devices": devices}})))
		}
		return base.RoundTrip(r)
	})}
	click := func(action string) reply {
		t.Helper()
		msg, err := f.deviceReply(f.ctx, f.pid, f.id, 1, 11, f.live, action)
		f.must(err)
		return msg
	}
	if msg := click("devices:main:1"); !strings.Contains(msg.Text, "Устройств · 7") {
		t.Fatal(msg)
	}
	devices = devices[:6]
	if msg := click("devices:main:1"); !strings.Contains(msg.Text, "устарела") {
		t.Fatal(msg)
	}
	if msg := click("device:main:" + devices[0].token(f.users[userName(f.id, 11, "main")])[:32]); msg.Rows[1][0]["callback_data"] != "devices:main" {
		t.Fatal(msg)
	}
	if msg := click("reissue:main"); msg.Rows[1][0]["callback_data"] != "account" {
		t.Fatal(msg)
	}
	f.chat(11, "/account")
	f.check("SELECT count(*)=0 FROM franchise_key_confirmations")
	click("reissue:main")
	f.audience(AudienceInput{Action: "ban", Chat: 11, Banned: true})
	f.check("SELECT count(*)=0 FROM franchise_key_confirmations")
	if _, err := f.deviceReply(f.ctx, f.pid, f.id, 1, 11, f.live, "devices:main"); !errors.Is(err, ErrAccess) {
		t.Fatal("banned device action", err)
	}
}

func TestPartnerTelegramContactLength(t *testing.T) {
	for name, want := range map[string]bool{"@abc": false, "@abcd": true, "@" + strings.Repeat("x", 32): true, "@" + strings.Repeat("x", 33): false, "@1bad": false} {
		if telegramContact.MatchString(name) != want {
			t.Fatal(name)
		}
	}
}
