package nativeengine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2/internal/franchise"
	"golang.org/x/crypto/bcrypt"
)

const (
	mixedSites  = 4
	mixedRounds = 40
	mixedJobs   = 6
)

var mixedRoutes = [...]string{"partner", "invoice_history", "invoice_create", "agent_poll"}

type mixedSite struct {
	service, host, squad, agentToken string
	partner                          int
	forms                            []string
}

// Keep every outbound request in this test process, including unexpected ones.
type mixedCashier struct{ calls atomic.Int64 }

func (c *mixedCashier) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != "POST" || req.URL.String() != "https://cardlink.link/api/v1/bill/create" {
		return nil, fmt.Errorf("unexpected outgoing request")
	}
	defer req.Body.Close()
	id := req.FormValue("order_id")
	if id == "" || req.FormValue("amount") != "900.00" || req.FormValue("currency_in") != "RUB" {
		return nil, fmt.Errorf("unexpected bill")
	}
	c.calls.Add(1)
	data := fmt.Sprintf(`{"success":true,"bill_id":"%s","link_page_url":"https://pay.invalid/%s/%s"}`, id, req.FormValue("shop_id"), id)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
}

// Different payers keep the history queries independent of new purchases.
func (s *mixedSite) prepareCheckout(t *testing.T, store franchise.Service) {
	t.Helper()
	ctx := t.Context()
	plan := franchise.Plan{Name: "Month", Days: 30, Devices: 3, Kopecks: 100000}
	planID := fmt.Sprintf("%x", sha256.Sum256(franchise.Encode(plan)))[:16]
	token := randomHex(24)
	err := store.Vault.Put(ctx, "franchise:billing:"+s.service+":cardlink", "franchise_merchant", []byte(token), nil)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE franchise_services SET live=jsonb_set(live,'{Plans}',$2::jsonb) WHERE id=$1`,
		s.service, franchise.Encode([]franchise.Plan{plan}))
	exec(`INSERT INTO franchise_merchants(service,provider,shop,token_digest,enabled)
 VALUES($1,'cardlink',$1,$2,true)`, s.service, fmt.Sprintf("%x", sha256.Sum256([]byte(token))))
	for i := range mixedRounds + 1 {
		chat := s.partner + 10 + i
		raw := randomHex(16)
		code, err := store.Vault.SealPaymentID(s.host, raw)
		if err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO franchise_clients(service,chat) VALUES($1,$2)`, s.service, chat)
		exec(`INSERT INTO franchise_store_sessions(service,chat,digest,epoch,expires)
 VALUES($1,$2,$3,1,now()+interval '10 minutes')`, s.service, chat, fmt.Sprintf("%x", sha256.Sum256([]byte(raw))))
		form := url.Values{"action": {"invoice"}, "amount": {"90000"}, "plan": {planID}, "provider": {"cardlink"}, "promo": {"TEN"}, "code": {code}}
		s.forms = append(s.forms, form.Encode())
	}
}

func localLoadDatabase(dsn string) bool {
	if dsn == "" {
		return false
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return false
	}
	local := func(host string) bool {
		return filepath.IsAbs(host) || net.ParseIP(host).IsLoopback()
	}
	for _, fallback := range cfg.Fallbacks {
		if !local(fallback.Host) {
			return false
		}
	}
	return local(cfg.Host)
}

func TestMixedCoreDatabaseScope(t *testing.T) {
	// Parse addresses only. A nonlocal fallback must reject the entire DSN.
	for host, want := range map[string]bool{
		"/tmp/fixture": true, "127.0.0.1": true, "::1": true,
		"192.0.2.1": false, "127.0.0.1,192.0.2.1": false, "fixture.invalid": false,
	} {
		if localLoadDatabase("host="+host+" sslmode=disable") != want {
			t.Errorf("unexpected scope for %s", host)
		}
	}
}

// Four customers per partner, each with ten delivered orders (one still held)
// plus an open invoice. Each 10% discount comes out of the partner's half.
// Services live only in the temporary schema. No bot or payment workers run.
func seedMixedSites(t *testing.T, exec func(string)) []mixedSite {
	t.Helper()
	sites := make([]mixedSite, mixedSites)
	for i := range sites {
		id := fmt.Sprintf("load%d", i)
		s := mixedSite{
			service: id, host: id + ".invalid",
			squad:   fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1),
			partner: 1000 + 100*i, agentToken: id + "-" + randomHex(24),
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(s.agentToken), bcrypt.MinCost)
		if err != nil {
			t.Fatal(err)
		}
		exec(fmt.Sprintf(`
 INSERT INTO nodes(id,project_id,name,ip,status,management_mode)
 VALUES ('%[1]s','p','%[1]s','192.0.2.%[5]d','active','axottle_managed');
 INSERT INTO agents(id,node_id,auth_token_hash,auth_token_prefix,status,last_heartbeat_at)
 VALUES ('%[1]s','%[1]s','%[6]s','%[7]s','online',now());
 WITH config AS (SELECT '{"Name":"%[1]s","Domain":"%[2]s","External":"%[3]s","Cabinet":{"Enabled":true},
   "Business":{"Partner":"%[4]d","Rate":5000,"Hold":7,"MaxDiscount":30}}'::jsonb AS body)
 INSERT INTO franchise_services(id,project_id,revision,draft,live,published,running)
 SELECT '%[1]s','p',1,body,body,1,true FROM config;
 INSERT INTO franchise_claims(resource,service)
 VALUES ('host:%[2]s','%[1]s'),('external:%[3]s','%[1]s');
 INSERT INTO franchise_promos(service,beneficiary,code,percent)
 VALUES ('%[1]s',%[4]d,'TEN',10);
 INSERT INTO franchise_clients(service,chat)
 SELECT '%[1]s',%[4]d+i FROM generate_series(0,4)i;
 INSERT INTO franchise_sessions(service,chat,epoch,digest)
 SELECT service,chat,1,encode(sha256(convert_to(lpad(chat::text,64,'0'),'UTF8')),'hex')
 FROM franchise_clients WHERE service='%[1]s';
 INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,provider,created_at,paid,delivered)
 SELECT chat||'-'||i,service,chat,'{"Name":"Month","Kopecks":100000}',90000,'RUB',
   CASE WHEN i=0 THEN 'invoiced' ELSE 'delivered' END,'cardlink',
   now()-age,CASE WHEN i>0 THEN now()-age END,CASE WHEN i>0 THEN now()-age END
 FROM franchise_clients CROSS JOIN (
   SELECT i, CASE WHEN i<2 THEN i ELSE i+7 END * interval '24 hours' AS age FROM generate_series(0,10)i
 ) history WHERE service='%[1]s' AND chat<>%[4]d;
 INSERT INTO franchise_splits(order_id,service,beneficiary,basis_points,gross,discount,share,delay_days,
                              used_promo,partner_funded,promo_code)
 SELECT id,service,%[4]d,5000,100000,10000,40000,7,true,true,'TEN'
 FROM franchise_orders WHERE service='%[1]s';
 INSERT INTO franchise_payouts(id,service,beneficiary,currency,amount,reference,actor,state)
 VALUES ('%[1]s','%[1]s',%[4]d,'RUB',10000,'fixture','fixture','reserved');`,
			id, s.host, s.squad, s.partner, i+10, hash, s.agentToken[:12]))
		sites[i] = s
	}
	return sites
}

type mixedSample struct {
	latency time.Duration
	err     error
	invoice string
}

// Only the in-process handler is timed. Decode and verify every response
// outside the latency sample, including ownership and queue order.
func (s mixedSite) run(ctx context.Context, store franchise.Service, agents *AgentPlane, route string, round int) (out mixedSample) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	w := httptest.NewRecorder()
	chat := s.partner
	if route == "agent_poll" {
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/agent/v1/tasks/poll?wait=0", nil)
		r.Header.Set("Authorization", "Bearer "+s.agentToken)
		start := time.Now()
		handled := agents.Handle(w, r)
		out.latency = time.Since(start)
		if !handled || w.Header().Get("X-Axottle-Engine") != "native-go" {
			out.err = fmt.Errorf("unhandled agent poll (HTTP %d)", w.Code)
		} else if round >= 0 && round < mixedJobs {
			var task leasedTaskEnvelope
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &task) != nil ||
				task.ID != fmt.Sprintf("%s-%d", s.service, round) || task.Kind != "metrics.collect_now" {
				out.err = fmt.Errorf("wrong task (HTTP %d)", w.Code)
			}
		} else if w.Code != 204 || w.Body.Len() != 0 {
			out.err = fmt.Errorf("expected empty queue (HTTP %d)", w.Code)
		}
	} else if route == "invoice_create" {
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/franchise-store/shop", strings.NewReader(s.forms[round+1]))
		r.Header.Set("X-Subscription-Host", s.host)
		r.Header.Set("X-Subscription-Squad", s.squad)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		start := time.Now()
		store.Store(w, r)
		out.latency = time.Since(start)
		const prefix = `href="https://pay.invalid/`
		html := w.Body.String()
		_, target, found := strings.Cut(html, prefix+s.service+"/")
		id, _, closed := strings.Cut(target, `"`)
		if w.Code != 200 || !found || !closed || id == "" || strings.Count(html, prefix) != 1 {
			out.err = fmt.Errorf("invalid test payment link (HTTP %d)", w.Code)
		} else {
			out.invoice = strings.Clone(id)
		}
	} else {
		body := `{"Action":"partner"}`
		if route == "invoice_history" {
			body = `{"Action":"poll"}`
			chat += 1 + max(round, 0)%4
		}
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/franchise-store/account", strings.NewReader(body))
		r.Header.Set("X-Subscription-Host", s.host)
		r.Header.Set("X-Subscription-Squad", s.squad)
		r.Header.Set("Origin", "https://"+s.host)
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "__Host-axottle-owner", Value: fmt.Sprintf("%064d", chat)})
		start := time.Now()
		store.Store(w, r)
		out.latency = time.Since(start)
		if w.Code != 200 {
			out.err = fmt.Errorf("HTTP %d", w.Code)
		} else if route == "partner" {
			var data struct {
				Balances []franchise.Balance
				Promos   []struct {
					Code    string
					Percent int
					Enabled bool
				}
				Hold, Rate, MaxDiscount int
			}
			expect := franchise.Balance{Beneficiary: strconv.Itoa(chat), Currency: "RUB",
				Earned: 1600000, Waiting: 160000, Reserved: 10000, Available: 1430000}
			if json.Unmarshal(w.Body.Bytes(), &data) != nil || len(data.Balances) != 1 || data.Balances[0] != expect ||
				data.Hold != 7 || data.Rate != 5000 || data.MaxDiscount != 30 || len(data.Promos) != 1 ||
				data.Promos[0].Code != "TEN" || data.Promos[0].Percent != 10 || !data.Promos[0].Enabled {
				out.err = fmt.Errorf("incorrect partner balance or promo")
			}
		} else {
			var bills []struct {
				ID, Currency, Status string
				Amount               int64
			}
			if json.Unmarshal(w.Body.Bytes(), &bills) != nil || len(bills) != 11 {
				out.err = fmt.Errorf("invalid invoice history")
			} else {
				for i, v := range bills {
					status := "delivered"
					if i == 0 {
						status = "invoiced"
					}
					if v.ID != fmt.Sprintf("%d-%d", chat, i) || v.Amount != 90000 || v.Currency != "RUB" || v.Status != status {
						out.err = fmt.Errorf("wrong invoice at index %d", i)
						break
					}
				}
			}
		}
	}
	if ctx.Err() != nil {
		out.err = ctx.Err()
	}
	return
}

// On a migrated, disposable local TEST_ENGINE_DATABASE_URL:
// AXOTTLE_TEST_MIXED_LOAD=1 go test -count=1 -timeout 60s -v ./internal/nativeengine -run '^TestMixedCoreLoadPostgres$'
// These are in-process handler latencies, not network or external gateway times.
func TestMixedCoreLoadPostgres(t *testing.T) {
	if os.Getenv("AXOTTLE_TEST_MIXED_LOAD") != "1" {
		t.Skip("set AXOTTLE_TEST_MIXED_LOAD=1 for the bounded mixed workload")
	}
	if !localLoadDatabase(os.Getenv("TEST_ENGINE_DATABASE_URL")) {
		t.Fatal("TEST_ENGINE_DATABASE_URL must use a disposable Unix socket or numeric loopback address")
	}
	db, exec := abuseTestDB(t)
	const workers = mixedSites * len(mixedRoutes)
	db.SetMaxOpenConns(workers)
	db.SetMaxIdleConns(workers)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	exec(`CREATE TABLE projects (LIKE public.projects INCLUDING ALL);
 CREATE TABLE secrets (LIKE public.secrets INCLUDING ALL);
 INSERT INTO projects(id,name) VALUES ('p','Fixture');`)
	vault, err := secretstore.New(db, randomHex(24))
	if err != nil {
		t.Fatal(err)
	}
	store := franchise.Service{DB: db, Vault: vault}
	if err := store.Init(ctx); err != nil {
		t.Fatal(err)
	}
	agents := NewAgentPlane(db, nil)
	cashier := &mixedCashier{}
	previous := http.DefaultTransport
	http.DefaultTransport = cashier
	defer func() { http.DefaultTransport = previous }()
	sites := seedMixedSites(t, exec)
	for i := range sites {
		sites[i].prepareCheckout(t, store)
	}
	// Warm authentication, verify all handlers before sampling, and
	// make each round contain the same mix even when one path is much faster.
	var results [len(mixedRoutes)][mixedSites * mixedRounds]mixedSample
	runRound := func(round int) {
		var group sync.WaitGroup
		start := make(chan struct{})
		for i, site := range sites {
			for route, name := range mixedRoutes {
				group.Go(func() {
					<-start
					results[route][mixedSites*max(round, 0)+i] = site.run(ctx, store, agents, name, round)
				})
			}
		}
		close(start)
		group.Wait()
	}
	runRound(-1)
	invoiceRoute := slices.Index(mixedRoutes[:], "invoice_create")
	firstBills := slices.Clone(results[invoiceRoute][:mixedSites])
	for route, name := range mixedRoutes {
		for _, s := range results[route][:mixedSites] {
			if s.err != nil {
				t.Fatalf("%s warmup: %v", name, s.err)
			}
		}
	}
	exec(fmt.Sprintf(`INSERT INTO agent_tasks(id,node_id,kind,created_at)
 SELECT id||'-'||i,id,'metrics.collect_now',now()-interval '1 minute'+i*interval '1 second'
 FROM nodes CROSS JOIN generate_series(0,%d)i WHERE id LIKE 'load%%'`, mixedJobs-1))

	// Heap samples and allocation deltas cover the test process including JSON
	// checks and httptest. They exclude PostgreSQL and are not an RSS estimate.
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	peak := before.HeapAlloc
	heap := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	start := time.Now()
	rounds := 0
	for rounds < mixedRounds && ctx.Err() == nil {
		runRound(rounds)
		rounds++
		metrics.Read(heap)
		peak = max(peak, heap[0].Value.Uint64())
	}
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	runtime.GC()
	metrics.Read(heap)
	count := rounds * workers
	t.Logf("workers=%d requests=%d elapsed=%s heap_before_B=%d heap_sampled_peak_B=%d heap_after_B=%d heap_after_gc_B=%d allocated_B_per_request=%d gc_cycles=%d",
		workers, count, elapsed, before.HeapAlloc, max(peak, after.HeapAlloc), after.HeapAlloc, heap[0].Value.Uint64(),
		(after.TotalAlloc-before.TotalAlloc)/uint64(max(1, count)), after.NumGC-before.NumGC)
	if rounds != mixedRounds || ctx.Err() != nil {
		t.Errorf("incomplete workload: %d/%d rounds: %v", rounds, mixedRounds, ctx.Err())
	}
	for route, name := range mixedRoutes {
		samples := results[route][:rounds*mixedSites]
		times := make([]time.Duration, 0, len(samples))
		var first error
		for _, s := range samples {
			if s.err != nil {
				if first == nil {
					first = s.err
				}
				continue
			}
			times = append(times, s.latency)
		}
		if first != nil {
			t.Errorf("%s failed %d/%d, first: %v", name, len(samples)-len(times), len(samples), first)
		}
		if len(times) == 0 {
			continue
		}
		slices.Sort(times)
		// Nearest-rank percentiles among successful responses only.
		p := func(percent int) time.Duration { return times[(percent*len(times)-1)/100] }
		t.Logf("%s requests=%d errors=%d p50=%s p95=%s p99=%s max=%s", name, len(samples), len(samples)-len(times), p(50), p(95), p(99), p(100))
	}
	var leased, invoices int
	err = db.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM agent_tasks WHERE status='leased' AND node_id=agent_id),
 (SELECT count(*) FROM franchise_orders WHERE status='invoiced')`).Scan(&leased, &invoices)
	const expected = mixedSites * (mixedRounds + 1) // includes warmup
	if err != nil || leased != mixedSites*mixedJobs || invoices != mixedSites*4+expected || cashier.calls.Load() != expected {
		t.Errorf("after workload: leased=%d open_invoices=%d creates=%d err=%v", leased, invoices, cashier.calls.Load(), err)
	}
	// Match each rendered checkout to the payer and beneficiary in one batch
	// after timing. An aggregate count alone would miss swapped links.
	rows, err := db.QueryContext(ctx, `SELECT o.service,o.chat,s.beneficiary,o.id
 FROM franchise_orders o JOIN franchise_splits s ON s.order_id=o.id AND s.service=o.service
 WHERE o.status='invoiced' AND o.external_id=o.id AND o.amount=90000 AND o.currency='RUB'
 AND o.invoice_url='https://pay.invalid/'||o.service||'/'||o.id
 AND s.share=40000 AND s.discount=10000 AND s.partner_funded AND s.delay_days=7 AND s.promo_code='TEN'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type bill struct {
		service       string
		chat, partner int
		id            string
	}
	pending := make(map[bill]bool, expected)
	for idx, result := range append(firstBills, results[invoiceRoute][:]...) {
		site := sites[idx%mixedSites]
		pending[bill{site.service, site.partner + 10 + idx/mixedSites, site.partner, result.invoice}] = true
	}
	for rows.Next() {
		var b bill
		if err := rows.Scan(&b.service, &b.chat, &b.partner, &b.id); err != nil {
			t.Fatal(err)
		}
		if !pending[b] {
			t.Fatal("payment link mismatched buyer, service or partner")
		}
		delete(pending, b)
	}
	if err := rows.Err(); err != nil || len(pending) > 0 {
		t.Fatalf("unmatched payment links=%d err=%v", len(pending), err)
	}
}
