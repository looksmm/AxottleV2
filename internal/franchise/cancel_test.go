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

func TestCardlinkToggleWithUnavailableRecheck(t *testing.T) {
	previous := billingHTTP
	t.Cleanup(func() { billingHTTP = previous })
	for _, tc := range []struct {
		reply  string
		closed bool
	}{
		{`{"id":"abc","activity":false}`, true},
		{`{"id":"abc","activity":"false","status":"PROCESS"}`, true},
		{`{"id":"abc","active":0}`, true},
		{`{"id":"abc","success":true,"activity":"0"}`, true},
		{`{"id":"other","activity":false}`, false},
		{`{"id":"abc","success":false,"activity":false}`, false},
		{`{"id":"abc","active":true,"activity":false}`, false},
		{`{"id":"abc"}`, false},
	} {
		var calls []string
		billingHTTP = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
			calls = append(calls, r.Method+" "+r.URL.Path)
			if r.Method == http.MethodPost {
				return response(tc.reply)
			}
			return nil, errors.New("status unavailable")
		})}
		m := merchant{provider: "cardlink"}
		got, err := m.cancelPending(t.Context(), bill{ID: "order", External: "abc", Amount: 19900})
		if len(calls) != 2 || calls[0] != "POST /api/v1/bill/toggle_activity" || calls[1] != "GET /api/v1/bill/status" {
			t.Fatal("expected a single toggle followed by a status read", calls)
		}
		if tc.closed && (got != "closed" || err != nil) || !tc.closed && (got != "" || !errors.Is(err, errProvider)) {
			t.Errorf("%s: state=%q err=%v", tc.reply, got, err)
		}
	}
}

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
	for i, tc := range []struct {
		name, provider, want string
		writes               int
	}{
		{"unpaid", "cryptobot", "cancelled", 1},
		{"paid", "cryptobot", "paid", 0},
		{"racing", "cryptobot", "paid", 1},
		{"lost", "cryptobot", "invoiced", 1},
		{"wrong_amount", "cryptobot", "invoiced", 0},
		{"rollypay", "rollypay", "closed", 0},
		{"rollypay_processing", "rollypay", "closed", 0},
		{"cardlink", "cardlink", "closed", 1},
		{"processing", "cardlink", "closed", 1},
		{"reject_400", "cardlink", "closed", 1},
		{"reject_422", "cardlink", "closed", 1},
		{"toggle_timeout", "cardlink", "closed", 1},
		{"cardlink_paid", "cardlink", "paid", 0},
		{"cardlink_racing", "cardlink", "paid", 1},
		{"cardlink_failed", "cardlink", "cancelled", 1},
		{"cardlink_wrong_amount", "cardlink", "invoiced", 0},
		{"already_inactive", "cardlink", "closed", 0},
		{"still_active", "cardlink", "closed", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider, scenario := tc.provider, tc.name
			nonce, oid, ext := uid(), uid(), fmt.Sprint(720+i)
			creator := guest("", nonce)
			q := selection{Kind: renew, Product: o.Live.Plans[0].Product, Request: nonce, Revision: o.Epoch, Provider: provider}
			plan, purchase, err := o.Live.product(q)
			must(err)
			run(`INSERT INTO franchise_orders(id,service,chat,plan,provider,amount,currency,status,client_request,external_id,invoice_url,retry,expires_at,purchase)
 VALUES($1,$2,45,$6,$3,19900,'RUB','invoiced',$4,$5,'https://example.org/bill',now()+interval '20 minutes',now()+interval '30 minutes',$7)`, oid, id, provider, creator.digestOf(nonce), ext, Encode(plan), Encode(purchase))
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
			browser := (scenario == "unpaid" || scenario == "processing") && os.Getenv("AXOTTLE_NATIVE_FRANCHISES") == "1"
			if browser {
				// Earlier cases may have queued a wake-up for a manual poll.
				select {
				case <-s.Billing:
				default:
				}
				result = make(chan string, 1)
				go func() {
					out, err := exec.CommandContext(ctx, "node", "cabinet_browser.cjs", server, host, nonce, "cancel", provider).CombinedOutput()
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
			posts, reads := 0, 0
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
						switch scenario {
						case "reject_400", "cardlink_racing", "reject_422":
							res, err := response(`{"error":"rejected"}`)
							res.StatusCode = 400
							if scenario == "reject_422" {
								res.StatusCode = 422
							}
							return res, err
						case "toggle_timeout":
							return nil, errors.New("timeout")
						case "processing":
							return response(fmt.Sprintf(`{"id":"%s","status":"PROCESS","active":0}`, ext))
						}
						return response(fmt.Sprintf(`{"id":"%s","status":"NEW","activity":"false"}`, ext))
					default:
						t.Error("unexpected mutation")
						return nil, errProvider
					}
				}
				reads++
				switch provider {
				case "rollypay":
					state := "created"
					if scenario == "rollypay_processing" {
						state = "processing"
					}
					if late {
						state = "paid"
					}
					return response(fmt.Sprintf(`{"payment_id":"%s","status":"%s","payment_currency":"RUB","order_id":"%s","amount":"199.00"}`, ext, state, oid))
				case "cardlink":
					if r.URL.Path != "/api/v1/bill/status" || r.URL.Query().Get("id") != ext {
						t.Error("unexpected status request")
					}
					state := "NEW"
					active := `"activity":true`
					amount := "199.00"
					switch {
					case late || scenario == "cardlink_paid" || scenario == "cardlink_racing" && posts > 0:
						state = "SUCCESS"
					case scenario == "cardlink_failed" && posts > 0:
						state = "FAIL"
					case scenario == "processing":
						state = "PROCESS"
					case scenario == "cardlink_wrong_amount":
						amount = "198.99"
					case scenario == "already_inactive":
						active = `"active":0`
					case scenario == "cardlink" && posts > 0:
						active = `"activity":false`
					}
					return response(fmt.Sprintf(`{"id":"%s","type":"NORMAL","success":true,"order_id":"%s","amount":"%s","currency_in":"RUB","status":"%s",%s}`, ext, oid, amount, state, active))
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
			poll(tc.want)
			if result != nil {
				if msg := <-result; msg != "" {
					t.Fatal(msg)
				}
			}
			if provider == "cardlink" && reads != 1+tc.writes {
				t.Fatal("expected a status check after each toggle attempt", reads)
			}
			if tc.want == "closed" {
				var hidden bool
				must(db.QueryRowContext(ctx, `SELECT invoice_url IS NULL AND NOT cancel_requested AND
 closed_at IS NOT NULL AND retry>now() FROM franchise_orders WHERE id=$1`, oid).Scan(&hidden))
				if !hidden {
					t.Fatal("closed invoice remained payable or unscheduled")
				}
				q.Request = uid()
				if _, err := s.orderCabinet(ctx, creator, q, false); err != nil {
					t.Fatal("closed invoice blocked a new checkout", err)
				}
				run("UPDATE franchise_orders SET retry=now(), closed_at=now()-interval '72 hours' WHERE id=$1", oid)
				switch scenario {
				case "still_active":
					poll("review")
				case "already_inactive":
					poll("cancelled")
				default:
					late = true
					poll("paid")
				}
				if scenario == "reject_422" {
					// A refused toggle does not void the entitlement. Deliver
					// the late payment once, without sending a real message.
					run("UPDATE franchise_orders SET notice=now() WHERE id=$1", oid)
					for _, want := range []bool{true, false} {
						if more, err := s.next(ctx); err != nil || more != want {
							t.Fatal("late delivery", more, err)
						}
					}
					var delivered bool
					must(db.QueryRowContext(ctx, `SELECT status='delivered' AND delivered IS NOT NULL AND charge=$2 FROM franchise_orders WHERE id=$1`, oid, "cardlink:"+ext).Scan(&delivered))
					if !delivered {
						t.Fatal("late payment did not renew the subscription")
					}
				}
			}
			if posts != tc.writes {
				t.Fatal("provider writes", posts)
			}
			if tc.want != "invoiced" {
				if _, e = s.requestCancellation(ctx, o, key); !errors.Is(e, ErrConflict) {
					t.Fatal("replay", e)
				}
			}
		})
	}
}
