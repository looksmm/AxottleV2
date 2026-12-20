package franchise

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"
)

func testCancellation(t *testing.T, ctx context.Context, s Service, o owner, session string, a account, server string) {
	db := s.DB
	id := o.Service
	host := o.Live.Domain
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	run := func(query string, args ...any) { t.Helper(); _, e := db.ExecContext(ctx, query, args...); must(e) }
	for _, provider := range []string{"cryptobot", "rollypay"} {
		key := uid()
		must(s.Vault.Put(ctx, merchantKey(id, provider), "franchise_billing", []byte(key), nil))
		defer s.Vault.Delete(context.Background(), merchantKey(id, provider))
		run("INSERT INTO franchise_merchants(service,provider,shop,token_digest,enabled) VALUES($1,$2,$3,$4,true)", id, provider, id, hash(key))
	}
	old := billingHTTP
	defer func() { billingHTTP = old }()
	guest := func(token, nonce string) owner {
		t.Helper()
		u, e := s.identify(ctx, host, o.Live.External)
		must(e)
		must(s.authorize(ctx, &u, token, accountRequest{Action: "cancelInvoice", Request: nonce, Access: keyProof(host, a)}))
		return u
	}
	for i, scenario := range []string{"unpaid", "paid", "racing", "processing", "lost", "rollypay", "cardlink", "wrong_amount"} {
		t.Run(scenario, func(t *testing.T) {
			provider := "cryptobot"
			switch scenario {
			case "cardlink", "rollypay":
				provider = scenario
			case "processing":
				provider = "cardlink"
			}
			nonce, oid, ext := uid(), uid(), fmt.Sprint(720+i)
			creator := guest("", nonce)
			run(`INSERT INTO franchise_orders(id,service,chat,plan,provider,amount,currency,status,client_request,external_id,invoice_url,retry,expires_at)
 VALUES($1,$2,45,'{"Name":"Продление"}',$3,19900,'RUB','invoiced',$4,$5,'https://example.org/bill',now()+interval '20 minutes',now()+interval '30 minutes')`, oid, id, provider, creator.digestOf(nonce), ext)
			defer run("DELETE FROM franchise_orders WHERE id=$1", oid)
			key := hash("cancel/" + oid)
			bystander := guest("", uid())
			foreign, e := s.history(ctx, bystander)
			must(e)
			if foreign[0].Cancel != "" {
				t.Fatal("cancellation leaked")
			}
			if _, e = s.requestCancellation(ctx, bystander, key); !errors.Is(e, ErrAccess) {
				t.Fatal("foreign cancellation", e)
			}
			for _, v := range []owner{creator, guest(session, uid()), o} {
				h, e := s.history(ctx, v)
				must(e)
				if h[0].Cancel != key {
					t.Fatal("cannot cancel own bill")
				}
			}
			var result chan string
			if scenario == "unpaid" && os.Getenv("AXOTTLE_NATIVE_FRANCHISES") == "1" {
				result = make(chan string, 1)
				go func() {
					out, err := exec.CommandContext(ctx, "node", "cabinet_browser.cjs", server, host, nonce, "cancel").CombinedOutput()
					if err != nil {
						result <- fmt.Sprintf("%v %s", err, out)
						return
					}
					result <- ""
				}()
				select {
				case <-s.Billing:
				case msg := <-result:
					t.Fatal("no cancellation signal", msg)
				case <-time.After(12 * time.Second):
					t.Fatal("no cancellation signal")
				}
			} else {
				who := creator
				if scenario == "paid" {
					who = o
				}
				_, e = s.accountAction(ctx, who, accountRequest{Action: "cancelInvoice", Order: key})
				must(e)
			}
			h, e := s.history(ctx, creator)
			must(e)
			if h[0].URL != "" || h[0].Status != "cancelling" || h[0].Cancel != "" {
				t.Fatal("still payable during cancellation")
			}
			posts := 0
			late := false
			billingHTTP = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method == "POST" {
					posts++
					switch r.URL.Path {
					case "/api/deleteInvoice":
						var body map[string]int
						if json.NewDecoder(r.Body).Decode(&body) != nil || body["invoice_id"] != 720+i {
							t.Error("wrong invoice")
						}
						if scenario == "lost" {
							return nil, errors.New("timeout")
						}
						return response(`{"ok":true,"result":true}`)
					case "/api/v1/bill/toggle_activity":
						if r.FormValue("active") != "0" || r.FormValue("id") != ext {
							t.Error("unexpected toggle")
						}
						return response(fmt.Sprintf(`{"id":"%s","status":"NEW","success":true,"activity":"false"}`, ext))
					default:
						t.Error("unexpected mutation")
						return nil, errProvider
					}
				}
				switch provider {
				case "rollypay":
					state := "created"
					if late {
						state = "paid"
					}
					return response(fmt.Sprintf(`{"payment_id":"%s","status":"%s","payment_currency":"RUB","order_id":"%s","amount":"199.00"}`, ext, state, oid))
				case "cardlink":
					state := "NEW"
					if scenario == "processing" {
						state = "PROCESS"
					}
					return response(fmt.Sprintf(`{"id":"%s","type":"NORMAL","success":true,"order_id":"%s","amount":"199.00","currency_in":"RUB","status":"%s","activity":%t}`, ext, oid, state, posts == 0))
				default:
					state := "active"
					if scenario == "paid" || scenario == "racing" && posts > 0 {
						state = "paid"
					}
					amount := 199
					if scenario == "wrong_amount" {
						amount = 1
					}
					if scenario == "unpaid" && posts > 0 {
						return response(`{"ok":true,"result":{"items":[]}}`)
					}
					return response(fmt.Sprintf(`{"ok":true,"result":{"items":[{"invoice_id":%s,"status":"%s","currency_type":"fiat","fiat":"RUB","payload":"%s","amount":%d}]}}`, ext, state, oid, amount))
				}
			})}
			poll := func(want string) {
				t.Helper()
				ran, e := s.pollAmount(ctx)
				if e != nil || !ran {
					t.Fatal("poll", e)
				}
				var status string
				var paid, charge bool
				must(db.QueryRowContext(ctx, "SELECT status,paid IS NOT NULL,charge IS NOT NULL FROM franchise_orders WHERE id=$1", oid).Scan(&status, &paid, &charge))
				if status != want || paid != (want == "paid") || paid != charge {
					t.Fatal("unexpected result", status, paid, charge)
				}
			}
			expected := "invoiced"
			switch scenario {
			case "unpaid":
				expected = "cancelled"
			case "paid", "racing":
				expected = "paid"
			case "cardlink", "rollypay":
				expected = "closed"
			}
			poll(expected)
			if result != nil {
				if msg := <-result; msg != "" {
					t.Fatal(msg)
				}
			}
			if scenario == "rollypay" {
				run("UPDATE franchise_orders SET retry=now() WHERE id=$1", oid)
				late = true
				poll("paid")
			}
			writes := 0
			switch scenario {
			case "racing", "unpaid", "cardlink", "lost":
				writes = 1
			}
			if posts != writes {
				t.Fatal("provider writes", posts)
			}
			if expected != "invoiced" {
				if _, e = s.requestCancellation(ctx, o, key); !errors.Is(e, ErrConflict) {
					t.Fatal("replay", e)
				}
			}
		})
	}
}
