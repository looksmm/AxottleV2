package franchise

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDismissUnissuedReview(t *testing.T) {
	f, o := cabinetFixture(t)
	o.Chat = 11
	o.Session = uid()
	f.exec("INSERT INTO franchise_sessions(service,chat,digest,epoch) VALUES($1,11,$2,1)", f.id, o.Session)
	f.exec("INSERT INTO franchise_merchants(service,provider,shop,token_digest,enabled) VALUES($1,'cardlink','test',$2,true)", f.id, uid())
	f.exec(`INSERT INTO franchise_orders(id,service,chat,plan,provider,currency,amount,status)
 VALUES('timeout',$1,11,$2,'cardlink','RUB',50000,'review')`, f.id, Encode(o.Live.Plans[0]))
	in := BusinessInput{Project: f.pid, ID: f.id, Revision: 1, Payment: "timeout"}
	closeOrder := func(in BusinessInput) error { return f.BusinessChange(f.ctx, f.pid, "admin", "dismiss", in) }
	q := selection{Kind: renew, Provider: "cardlink", Request: uid(), Revision: 1, Product: productID(o.Live.Plans[0])}
	if _, err := f.orderCabinet(f.ctx, o, q, false); !errors.Is(err, errOpenOrder) {
		t.Fatalf("expected blocked checkout, got %v", err)
	}
	report, err := f.Report(f.ctx, f.pid, f.id)
	f.must(err)
	if len(report.Orders) != 1 || !report.Orders[0].CanDismiss {
		t.Fatal(report.Orders)
	}
	stale := in
	stale.Revision++
	if closeOrder(stale) != ErrConflict || f.BusinessChange(f.ctx, "wrong", "admin", "dismiss", in) != ErrAccess || f.BusinessChange(f.ctx, f.pid, "", "dismiss", in) != ErrAccess {
		t.Fatal("missing project, actor or revision guard")
	}
	for _, state := range []string{"external_id='issued'", "invoice_url='https://example.test/pay'", "paid=now()", "charge='paid'", "delivered=now()", "status='invoiced'", "status='paid'", "status='creating'", "provider=NULL"} {
		f.exec("UPDATE franchise_orders SET " + state)
		if err := closeOrder(in); err != ErrConflict {
			t.Fatalf("dismissed %s: %v", state, err)
		}
		f.exec("UPDATE franchise_orders SET status='review',provider='cardlink',external_id=NULL,invoice_url=NULL,paid=NULL,delivered=NULL,charge=NULL")
	}
	f.must(closeOrder(in))
	if closeOrder(in) != ErrConflict {
		t.Fatal("dismissed twice")
	}
	f.check("SELECT status='cancelled' AND detail<>'' AND checked_at IS NOT NULL AND paid IS NULL FROM franchise_orders")
	if _, err := f.orderCabinet(f.ctx, o, q, false); err != nil {
		t.Fatalf("checkout still blocked: %v", err)
	}
}

func TestPausedCabinetUsesHorizon(t *testing.T) {
	f, o := cabinetFixture(t)
	n := f.access(11, 101, "main", time.Now().Add(time.Hour))
	a := f.users[n]
	h := httptest.NewServer(http.HandlerFunc(f.Store))
	defer h.Close()
	g := gate{transport: h.Client().Transport, store: h.URL, themes: &themeCache{}}
	page := func() string {
		req := httptest.NewRequest("GET", "https://"+f.live.Domain+"/issued", nil)
		req.Header.Set("Accept", "text/html")
		req.Header.Set("User-Agent", "Mozilla/5.0")
		w := httptest.NewRecorder()
		if !g.branded(w, req, f.live.Domain, external, a) || w.Code != 200 {
			t.Fatal(w.Code)
		}
		return w.Body.String()
	}
	if !strings.Contains(page(), "data-access=") {
		t.Fatal("cabinet missing")
	}
	f.exec("UPDATE franchise_services SET running=false")
	for _, cached := range []bool{true, false} {
		if !cached {
			g.themes = &themeCache{}
		}
		if html := page(); !strings.Contains(html, `id="account-data">`) || strings.Contains(html, "data-access=") || strings.Contains(html, keyProof(o.Live.Domain, a)) || !strings.Contains(html, `"Cabinet":false`) {
			t.Fatal("paused subscription not read-only", cached)
		}
	}
	v, err := f.site(f.ctx, o.Live.Domain, external, false)
	f.must(err)
	if v.Cabinet || v.OffersRenewal || len(v.Plans) > 0 {
		t.Fatal("sales open on pause")
	}
	if _, err := f.identify(f.ctx, o.Live.Domain, external); err != ErrAccess {
		t.Fatal("paused cabinet login accepted")
	}
}

func TestArtworkPressureOnChangedDomain(t *testing.T) {
	f := newNoticeTest(t)
	f.exec(`UPDATE franchise_services SET draft=jsonb_set(draft,'{Domain}','"new.example"')`)
	f.exec(`INSERT INTO franchise_claims(resource,service) VALUES('host:new.example',$1)`, f.id)
	put := func(body, ext string) string {
		t.Helper()
		v, err := f.saveImage(f.ctx, f.pid, f.id, "1", []byte(body), ext)
		f.must(err)
		if v != "https://new.example"+bannerPath+hash(body)+ext {
			t.Fatal(v)
		}
		return v
	}
	logo := put("brand", ".jpg")
	icon := put("icon", ".ico")
	banner := put("help", ".jpg")
	put("orphan", ".jpg")
	f.exec("UPDATE franchise_services SET draft=draft||$1::jsonb,live=live||$2::jsonb", Encode(obj{"Favicon": icon}), Encode(obj{"Logo": strings.Replace(logo, "new.example", f.live.Domain, 1)}))
	f.exec(`INSERT INTO franchise_history(service,revision,actor,action,config) VALUES($1,1,'test','publish',$2)`, f.id, Encode(obj{"Screens": obj{"help": obj{"Image": banner}}}))
	for i := range 96 {
		put(fmt.Sprint(i), ".jpg")
	}
	put("0", ".jpg")
	for i := range 8 {
		put(fmt.Sprint("batch", i), ".jpg")
	}
	f.check("SELECT count(*)<100 AND count(*) FILTER(WHERE digest=ANY($1::text[]))=4 AND NOT bool_or(digest=$2) FROM franchise_banners", []string{hash("brand"), hash("icon"), hash("help"), hash("0")}, hash("orphan"))
	for i := range 8 {
		f.check("SELECT EXISTS(SELECT FROM franchise_banners WHERE digest=$1)", hash(fmt.Sprint("batch", i)))
	}
	// Even if all previous images are referenced, a new upload is possible.
	for i := range 105 {
		url := put(fmt.Sprint("saved", i), ".jpg")
		f.exec("INSERT INTO franchise_history(service,revision,actor,action,config) VALUES($1,$2,'test','save',$3)", f.id, i+2, Encode(obj{"BotAvatar": url}))
	}
	put("next", ".ico")
	f.check("SELECT count(*)>=109 FROM franchise_banners")
}

func TestRenewalSeatCapPreservesCreditAndQuota(t *testing.T) {
	now := time.Now()
	main := account{ID: 1, Status: "LIMITED", ExpireAt: now.Add(time.Hour), HWIDDeviceLimit: 15, TrafficLimitStrategy: "NO_RESET", TrafficLimitBytes: 5 * gib, UserTraffic: &trafficUsage{UsedTrafficBytes: 6 * gib}}
	other := main
	other.ID = 2
	other.TrafficLimitBytes = 10 * gib
	v := snapshot{Extra: 12, Keys: map[string]account{"main": main, "wl": other}}
	p := Plan{Days: 30, Devices: 5, Squads: []string{primary}, Extra: []string{wl}, GB: 4, ExtraGB: 2}
	q := purchase{Kind: renew, Max: 15}
	goal, err := allocate(v, p, q, now)
	if err != nil || goal.Extra != 12 || goal.Keys["main"].After.Devices != 15 || goal.Keys["wl"].After.Devices != 15 || goal.Keys["main"].After.Limit != 10*gib || goal.Keys["wl"].After.Limit != 12*gib {
		t.Fatal(goal, err)
	}
	q.Seats = 1
	if _, err := allocate(v, p, q, now); err != errSeats {
		t.Fatal("accepted unusable seat", err)
	}
	q.Seats = 0
	q.Max = 14
	if _, err := allocate(v, p, q, now); err != errSeats {
		t.Fatal("reduced current limit", err)
	}
}

func TestTrialLimitsInState(t *testing.T) {
	f, o := cabinetFixture(t)
	o.Chat = 11
	o.Live.Trial = &Plan{Days: 3, Devices: 1, GB: 7, Extra: []string{wl}, ExtraGB: 2}
	v, err := f.accountAction(f.ctx, o, accountRequest{Action: "state"})
	f.must(err)
	trial := v.(obj)["Trial"].(obj)
	if trial["GB"] != 7 || trial["ExtraGB"] != 2 || trial["Extra"] != true {
		t.Fatal(trial)
	}
}

func TestCardlinkExpiryAndLateOverpayment(t *testing.T) {
	f, _ := cabinetFixture(t)
	key := uid()
	f.must(f.Vault.Put(f.ctx, merchantKey(f.id, "cardlink"), "franchise_merchant", []byte(key), nil))
	f.exec("INSERT INTO franchise_merchants(service,provider,shop,token_digest,enabled) VALUES($1,'cardlink','shop',$2,true)", f.id, hash(key))
	f.exec(`INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,provider,external_id,expires_at)
 VALUES('ord',$1,11,$2,9900,'RUB','invoiced','cardlink','abc',now()-interval '1 minute')`, f.id, Encode(f.live.Plans[0]))
	f.exec(`INSERT INTO franchise_splits(order_id,service,beneficiary,basis_points,gross,discount,share,delay_days,used_promo) VALUES('ord',$1,11,0,10000,100,0,0,true)`, f.id)
	checkDiscount := func(n int64) {
		tx, err := f.DB.BeginTx(f.ctx, nil)
		f.must(err)
		defer tx.Rollback()
		uses, spent, err := discountUsage(f.ctx, tx, f.id)
		f.must(err)
		if uses != n || spent != n*100 {
			t.Fatal(uses, spent, n)
		}
	}
	state, amount := "NEW", "99.00"
	billingHTTP = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Query().Get("id") != "abc" {
			t.Fatal(r.Method, r.URL.Path)
		}
		return response(fmt.Sprintf(`{"success":true,"id":"abc","order_id":"ord","type":"NORMAL","currency_in":"RUB","amount":%s,"status":"%s","activity":false}`, amount, state))
	})}
	poll := func() {
		t.Helper()
		ok, err := f.pollAmount(f.ctx)
		f.must(err)
		if !ok {
			t.Fatal("no poll")
		}
	}
	checkDiscount(1)
	poll()
	f.check("SELECT status='cancelled' AND closed_at IS NULL AND detail LIKE '%истёк%' FROM franchise_orders")
	f.check("SELECT NOT EXISTS(SELECT FROM franchise_notices WHERE kind='declined')")
	if ok, err := f.pollAmount(f.ctx); err != nil || ok {
		t.Fatal("polled expiry", err)
	}
	// Cancellation was requested before the deadline. The worker first sees
	// an already inactive NEW bill after the deadline, without a toggle.
	f.exec("UPDATE franchise_orders SET status='invoiced',cancel_requested=true,retry=now()")
	poll()
	f.check("SELECT status='cancelled' AND closed_at IS NULL AND NOT cancel_requested FROM franchise_orders")
	if ok, err := f.pollAmount(f.ctx); err != nil || ok {
		t.Fatal("queued cancellation kept polling after expiry", err)
	}
	// A processing bill is different. Closing it manually after the same
	// deadline still needs late settlement checks even if the toggle worked.
	state = "PROCESS"
	status := billingHTTP.Transport
	billingHTTP = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == "POST" {
			r.Body.Close()
			return response(`{"id":"abc","activity":false}`)
		}
		return status.RoundTrip(r)
	})}
	f.exec("UPDATE franchise_orders SET status='invoiced',cancel_requested=true,retry=now()")
	poll()
	f.check("SELECT status='closed' AND closed_at IS NOT NULL AND paid IS NULL FROM franchise_orders")
	billingHTTP.Transport = status
	f.exec("UPDATE franchise_orders SET retry=now()")
	checkDiscount(0)
	state, amount = "OVERPAID", "100.00"
	poll()
	f.check("SELECT status='closed' AND paid IS NULL FROM franchise_orders")
	amount = "99.00"
	f.exec("UPDATE franchise_orders SET retry=now()")
	poll()
	f.check("SELECT status='paid' AND charge='cardlink:abc' AND paid IS NOT NULL AND amount=9900 FROM franchise_orders")
	checkDiscount(1)
}

func TestMovingDevicePages(t *testing.T) {
	f, _ := cabinetFixture(t)
	f.access(11, 101, "main", time.Now().Add(time.Hour))
	prior := hash(fmt.Sprintf("%s/11/old", f.id))
	f.exec("UPDATE franchise_clients SET known_devices=$1", Encode([]string{prior}))
	base := remoteClient.Transport
	total := 502
	remoteClient = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/hwid/devices/101" {
			// An incomplete individual response cannot confirm a removal.
			return response(`{"response":{"devices":[],"total":1}}`)
		}
		if r.URL.Path != "/api/hwid/devices" {
			return base.RoundTrip(r)
		}
		rows := []hwRecord{}
		n := 501
		switch r.URL.Query().Get("start") {
		case "0":
			for i := range 499 {
				rows = append(rows, hwRecord{UserID: 99, HWID: fmt.Sprint(i)})
			}
			rows = append(rows, hwRecord{UserID: 101, HWID: "new", DeviceModel: "Tablet"})
		case "500":
			n = total
			if n >= 501 {
				rows = append(rows, hwRecord{UserID: 101, HWID: "new", DeviceModel: "Tablet"})
			}
			if n == 502 {
				rows = append(rows, hwRecord{UserID: 99, HWID: "last"})
			}
		default:
			t.Fatal("unexpected page")
		}
		return response(string(Encode(obj{"response": obj{"total": n, "devices": rows}})))
	})}
	for _, total = range []int{502, 501, 499} {
		f.exec("UPDATE franchise_services SET devices_due=now()")
		ok, err := f.scanDevices(f.ctx)
		f.must(err)
		if !ok {
			t.Fatal("no scan")
		}
		f.check("SELECT jsonb_array_length(known_devices)=2 AND known_devices ? $1 FROM franchise_clients WHERE chat=11", prior)
		f.check("SELECT count(*)=1 FROM franchise_notices WHERE kind='device'")
	}
	remoteClient.Transport = base
	f.inventory = []hwRecord{{UserID: 101, HWID: "new"}}
	f.exec("UPDATE franchise_services SET devices_due=now()")
	_, err := f.scanDevices(f.ctx)
	f.must(err)
	f.check("SELECT jsonb_array_length(known_devices)=1 FROM franchise_clients WHERE chat=11")
}

func TestDeviceChecksDuringContinuousChurn(t *testing.T) {
	f, _ := cabinetFixture(t)
	f.access(11, 101, "main", time.Now().Add(time.Hour))
	f.access(11, 102, "wl", time.Now().Add(time.Hour))
	f.exec("UPDATE franchise_clients SET known_devices=NULL")
	base := remoteClient.Transport
	main := []hwRecord{{UserID: 101, HWID: "legacy"}}
	wl := []hwRecord{{UserID: 102, HWID: "legacy"}}
	invalid, checks := true, 0
	remoteClient = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		var rows []hwRecord
		switch r.URL.Path {
		case "/api/hwid/devices":
			// Every global scan loses an unrelated row between pages.
			if r.URL.Query().Get("start") == "0" {
				for i := range 500 {
					rows = append(rows, hwRecord{UserID: 99, HWID: fmt.Sprint(i)})
				}
				return response(string(Encode(obj{"response": obj{"total": 501, "devices": rows}})))
			}
			return response(`{"response":{"total":500,"devices":[]}}`)
		case "/api/hwid/devices/101":
			checks++
			rows = main
		case "/api/hwid/devices/102":
			checks++
			if invalid {
				return response(`{"response":{"devices":[]}}`)
			}
			rows = wl
		default:
			return base.RoundTrip(r)
		}
		return response(string(Encode(obj{"response": obj{"total": len(rows), "devices": rows}})))
	})}
	scan := func() {
		t.Helper()
		f.exec("UPDATE franchise_services SET devices_due=now()")
		ok, err := f.scanDevices(f.ctx)
		f.must(err)
		if !ok {
			t.Fatal("no scan")
		}
	}
	scan()
	f.check("SELECT known_devices IS NULL FROM franchise_clients")
	invalid = false
	scan()
	f.check("SELECT jsonb_array_length(known_devices)=1 FROM franchise_clients")
	f.check("SELECT count(*)=0 FROM franchise_notices")
	main = []hwRecord{{UserID: 101, HWID: "new", DeviceModel: "Tablet"}}
	wl = []hwRecord{{UserID: 102, HWID: "new"}}
	scan()
	scan()
	f.check("SELECT jsonb_array_length(known_devices)=1 AND known_devices ? $1 FROM franchise_clients", hash(f.id+"/11/new"))
	f.check("SELECT count(*)=1 AND min(data->>'Device')='Tablet' FROM franchise_notices")
	main, wl = []hwRecord{}, []hwRecord{}
	invalid = true
	scan()
	f.check("SELECT jsonb_array_length(known_devices)=1 FROM franchise_clients")
	invalid = false
	scan()
	f.check("SELECT jsonb_array_length(known_devices)=0 FROM franchise_clients")
	scan()
	if checks != 12 {
		t.Fatalf("unexpected individual checks: %d", checks)
	}
}
