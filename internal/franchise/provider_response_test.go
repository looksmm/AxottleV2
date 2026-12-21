package franchise

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// A response can contain a complete JSON object and still lose the end of
// the HTTP body. Such a read must not confirm payment or change access.
func TestInterruptedProviderResponses(t *testing.T) {
	const paid = `{"success":true,"type":"NORMAL","id":"bill1","order_id":"order1","status":"SUCCESS","amount":"900.00","currency_in":"RUB"}`
	const user = `{"response":{"id":91}}`
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := user
		if r.URL.Path == "/api/v1/bill/status" {
			data = paid
		} else if r.URL.Path != "/api/users/91" {
			w.WriteHeader(404)
			return
		}
		switch r.Header.Get("X-Fixture-Response") {
		case "cut":
			w.Header().Set("Content-Length", strconv.Itoa(len(data)+1))
		case "extra":
			data += "{}"
		case "too-large":
			if data == paid {
				data += strings.Repeat(" ", (128<<10)-len(data)+1)
			}
		case "limit":
			if data == paid {
				data += strings.Repeat(" ", (128<<10)-len(data))
			}
		}
		_, _ = io.WriteString(w, data)
	}))
	defer server.Close()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	prevBilling, prevRemote := billingHTTP, remoteClient
	defer func() { billingHTTP, remoteClient = prevBilling, prevRemote }()
	for _, mode := range []string{"cut", "extra", "too-large", "limit", "ok"} {
		t.Run(mode, func(t *testing.T) {
			// Route both fixed provider URLs to the loopback TLS listener.
			client := &http.Client{Transport: payTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host != "rw.invalid" && req.URL.Host != "cardlink.link" {
					return nil, fmt.Errorf("unexpected provider")
				}
				test := req.Clone(req.Context())
				test.URL.Host, test.Host = target.Host, target.Host
				test.Header.Set("X-Fixture-Response", mode)
				return server.Client().Transport.RoundTrip(test)
			})}
			billingHTTP, remoteClient = client, client
			m := merchant{provider: "cardlink", token: "fixture"}
			status, err := m.check(t.Context(), bill{ID: "order1", External: "bill1", Amount: 90000})
			if mode == "ok" || mode == "limit" {
				if status != "paid" || err != nil {
					t.Error("did not recover after an interrupted response")
				}
			} else if status != "" || err != errProvider {
				t.Error("incomplete or oversized payment confirmation accepted")
			}
			var account struct{ ID int }
			rw := remote{base: "https://rw.invalid/api", token: "fixture"}
			err = rw.call(t.Context(), "GET", "/users/91", nil, &account)
			if mode == "cut" || mode == "extra" {
				if err != errRemote || account.ID != 0 {
					t.Error("incomplete or ambiguous subscription response accepted")
				}
			} else if err != nil || account.ID != 91 {
				t.Error("valid subscription response rejected")
			}
		})
	}
}

func TestProviderCheckResponses(t *testing.T) {
	previous := billingHTTP
	t.Cleanup(func() { billingHTTP = previous })
	tests := []struct {
		provider, body string
		valid          bool
	}{
		{"cardlink", `{"success":true,"data":[]}`, true},
		{"cardlink", `{"success":true,"data":[{"id":"bill1","error":null}]}`, true},
		{"cardlink", `{"success":true,"data":[null]}`, false},
		{"cardlink", `{"success":true,"data":[{}]}`, false},
		{"cardlink", `{"success":true,"error":"denied","data":[]}`, false},
		{"cardlink", `{"success":true,"data":[{"error":"unavailable"}]}`, false},
		{"rollypay", `{"total":2,"items":[{"payment_id":"p"}]}`, true},
		{"rollypay", `{"total":1,"items":[{"errors":["malformed"]}]}`, false},
		{"rollypay", `{"total":0,"items":[{"payment_id":"p"}]}`, false},
		{"rollypay", `{"total":0,"items":null}`, false},
		{"rollypay", `{"total":0,"items":[],"error":"timeout"}`, false},
		{"rollypay", `{"total":0,"items":[]} {}`, false},
		{"cryptobot", `{"ok":true,"result":{"app_id":1},"error":{"code":401}}`, false},
		{"cryptobot", `{"ok":true,"result":{}}`, false},
	}
	for i, tc := range tests {
		billingHTTP = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method != "GET" {
				t.Fatal("check was not a read")
			}
			return response(tc.body)
		})}
		err := (merchant{provider: tc.provider, token: "test-key", shop: "shop"}).probe(t.Context())
		if (err == nil) != tc.valid || (err != nil && ConnectionFailure(err) != "merchant_unavailable") {
			t.Errorf("%s example %d: unexpected result %v", tc.provider, i, err)
		}
	}
}
