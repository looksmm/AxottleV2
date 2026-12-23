package franchise

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// This client only talks to fixed payment endpoints. Never proxy a provider's
// redirect with the merchant credentials, or forward its response to a browser.
var billingHTTP = &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var errDeclined = errors.New("Касса отклонила создание счёта.")
var errProvider = errors.New("Касса не подтвердила запрос. Проверьте ключ, валюту и доступность API.")
var decimal = regexp.MustCompile(`^([0-9]{1,10})(?:\.([0-9]{1,2})0*)?$`)

func kopecks(n json.Number) int64 {
	m := decimal.FindStringSubmatch(n.String())
	if m == nil {
		return -1
	}
	r, _ := strconv.ParseInt(m[1], 10, 64)
	k, _ := strconv.ParseInt((m[2] + "00")[:2], 10, 64)
	return r*100 + k
}

type merchant struct{ provider, token, shop string }
type invoice struct{ ID, URL string }
type bill struct {
	ID       string
	Amount   int64
	External string
}

func providerName(s string) bool { return s == "cardlink" || s == "rollypay" || s == "cryptobot" }

// Require the entire HTTP body and exactly one JSON value before using any
// provider result. An EOF from a size-limited decoder is not proof that the
// provider finished sending the response.
func readProviderJSON(res *http.Response, limit int64, dst any) bool {
	if res.ContentLength > limit {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(data)) > limit || (res.ContentLength > 0 && int64(len(data)) != res.ContentLength) {
		return false
	}
	return json.Unmarshal(data, dst) == nil
}

func (m merchant) request(ctx context.Context, path string, body any, dst any) error {
	var base string
	switch m.provider {
	case "cardlink":
		base = "https://cardlink.link/api/v1/"
	case "rollypay":
		base = "https://rollypay.io/api/v1/"
	case "cryptobot":
		base = "https://pay.crypt.bot/api/"
	default:
		return errProvider
	}
	method, kind, raw := "GET", "application/json", ""
	if body != nil {
		method = "POST"
		if form, ok := body.(url.Values); ok {
			raw = form.Encode()
			kind = "application/x-www-form-urlencoded"
		} else {
			raw = string(Encode(body))
		}
	}
	req, e := http.NewRequestWithContext(ctx, method, base+path, strings.NewReader(raw))
	if e != nil {
		return errProvider
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", kind)
	}
	switch m.provider {
	case "cardlink":
		req.Header.Set("Authorization", "Bearer "+m.token)
	case "rollypay":
		req.Header.Set("X-API-Key", m.token)
		req.Header.Set("X-Nonce", uid())
	case "cryptobot":
		req.Header.Set("Crypto-Pay-API-Token", m.token)
	}
	res, e := billingHTTP.Do(req)
	if e != nil {
		return errProvider
	}
	defer res.Body.Close()
	if method == "GET" && (res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden) {
		return errMerchantDenied
	}
	if method == "POST" && (res.StatusCode == 400 || res.StatusCode == 401 || res.StatusCode == 403 || res.StatusCode == 422) {
		return errDeclined
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return errProvider
	}
	if !readProviderJSON(res, 128<<10, dst) {
		return errProvider
	}
	return nil
}
func truth(v json.RawMessage) bool { return string(v) == "true" || string(v) == `"true"` }

// Cardlink calls the flag active in its schema and activity in example
// responses. Missing or contradictory flags do not confirm deactivation.
type cardlinkActivity struct {
	Active, Activity json.RawMessage
}

func (v cardlinkActivity) inactive() bool {
	for _, field := range []json.RawMessage{v.Active, v.Activity} {
		switch string(field) {
		case "", "false", `"false"`, "0", `"0"`:
		default:
			return false
		}
	}
	return len(v.Active) != 0 || len(v.Activity) != 0
}

func (m merchant) create(ctx context.Context, b bill) (invoice, error) {
	amt := fmt.Sprintf("%d.%02d", b.Amount/100, b.Amount%100)
	var in invoice
	switch m.provider {
	case "cardlink":
		var v struct {
			Success json.RawMessage
			ID      string `json:"bill_id"`
			Link    string `json:"link_page_url"`
		}
		if err := m.request(ctx, "bill/create", url.Values{"type": {"normal"}, "amount": {amt}, "shop_id": {m.shop}, "order_id": {b.ID}, "currency_in": {"RUB"}, "ttl": {"1800"}, "description": {"Подписка"}}, &v); err != nil {
			return in, err
		}
		if string(v.Success) == "false" || string(v.Success) == `"false"` {
			return in, errDeclined
		}
		if !truth(v.Success) {
			return in, errProvider
		}
		in = invoice{v.ID, v.Link}
	case "rollypay":
		var v struct {
			ID    string `json:"payment_id"`
			Order string `json:"order_id"`
			Link  string `json:"pay_url"`
			Test  bool
		}
		if err := m.request(ctx, "payments", obj{"amount": amt, "payment_currency": "RUB", "order_id": b.ID}, &v); err != nil {
			return in, err
		}
		if v.Test || v.Order != b.ID {
			return in, errProvider
		}
		in = invoice{v.ID, v.Link}
	case "cryptobot":
		var v struct {
			OK     bool
			Result struct {
				ID   int64  `json:"invoice_id"`
				Link string `json:"bot_invoice_url"`
			}
		}
		if err := m.request(ctx, "createInvoice", obj{"currency_type": "fiat", "fiat": "RUB", "amount": amt, "payload": b.ID, "expires_in": 1800, "allow_comments": false}, &v); err != nil {
			return in, err
		}
		if !v.OK || v.Result.ID <= 0 {
			return in, errProvider
		}
		in = invoice{strconv.FormatInt(v.Result.ID, 10), v.Result.Link}
	}
	if !idRE.MatchString(in.ID) || !goodURL(in.URL) {
		return invoice{}, errProvider
	}
	return in, nil
}

// Match the merchant's identifier and the exact invoiced RUB amount even
// when the actual transfer was made in a cryptocurrency.
func (m merchant) check(ctx context.Context, b bill) (string, error) {
	state, err := m.invoiceState(ctx, b)
	if state == "declined" {
		state = "failed"
	}
	return state, err
}

// Keep a confirmed refusal distinct from expiration and cancellation for
// subscriber notifications. All three are terminal for billing.
func (m merchant) invoiceState(ctx context.Context, b bill) (string, error) {
	if b.Amount <= 0 || !idRE.MatchString(b.External) {
		return "", errProvider
	}
	switch m.provider {
	case "cardlink":
		var v struct {
			cardlinkActivity
			Success          json.RawMessage
			ID, Status, Type string
			Amount           json.Number
			Currency         string `json:"currency_in"`
			Order            string `json:"order_id"`
		}
		if m.request(ctx, "bill/status?id="+url.QueryEscape(b.External), nil, &v) != nil || !truth(v.Success) || v.Type != "NORMAL" || v.ID != b.External || v.Order != b.ID || kopecks(v.Amount) != b.Amount || v.Currency != "RUB" {
			return "", errProvider
		}
		switch v.Status {
		case "SUCCESS", "OVERPAID":
			return "paid", nil
		case "PROCESS", "UNDERPAID":
			return "processing", nil
		case "NEW":
			if v.inactive() {
				return "closed", nil
			}
			return "pending", nil
		case "FAIL":
			return "declined", nil
		}
	case "rollypay":
		var v struct {
			ID       string `json:"payment_id"`
			Order    string `json:"order_id"`
			Currency string `json:"payment_currency"`
			Amount   json.Number
			Status   string
			Test     bool
			Sandbox  bool `json:"is_test"`
		}
		if m.request(ctx, "payments/"+b.External, nil, &v) != nil || v.Test || v.Sandbox || v.ID != b.External || v.Order != b.ID || kopecks(v.Amount) != b.Amount || v.Currency != "RUB" {
			return "", errProvider
		}
		switch v.Status {
		case "paid":
			return "paid", nil
		case "processing", "pending", "waiting":
			return "processing", nil
		case "created":
			return "pending", nil
		case "failed":
			return "declined", nil
		case "expired", "cancelled", "canceled":
			return "failed", nil
		}
	case "cryptobot":
		var v struct {
			OK     bool
			Result struct {
				Items []struct {
					ID                    int64  `json:"invoice_id"`
					Type                  string `json:"currency_type"`
					Fiat, Payload, Status string
					Amount                json.Number
				}
			}
		}
		if m.request(ctx, "getInvoices?invoice_ids="+url.QueryEscape(b.External), nil, &v) != nil || !v.OK || v.Result.Items == nil {
			return "", errProvider
		}
		if len(v.Result.Items) == 0 {
			return "", errInvoiceGone
		}
		if len(v.Result.Items) != 1 {
			return "", errProvider
		}
		i := v.Result.Items[0]
		if strconv.FormatInt(i.ID, 10) != b.External || i.Type != "fiat" || i.Fiat != "RUB" || i.Payload != b.ID || kopecks(i.Amount) != b.Amount {
			return "", errProvider
		}
		switch i.Status {
		case "paid":
			return "paid", nil
		case "active":
			return "pending", nil
		case "expired":
			return "failed", nil
		}
	}
	return "", errProvider
}

type probeErrors struct {
	Error, Errors json.RawMessage
}

func (e probeErrors) clear() bool {
	for _, v := range []json.RawMessage{e.Error, e.Errors} {
		switch string(v) {
		case "", "null", "false", `""`, "[]":
		default:
			return false
		}
	}
	return true
}

// A successful search may be empty. A missing list, null item or primitive
// value does not confirm that we reached the provider's search API.
func validSearchResults(items []map[string]json.RawMessage) bool {
	if items == nil {
		return false
	}
	for _, item := range items {
		if len(item) == 0 || !(probeErrors{item["error"], item["errors"]}).clear() {
			return false
		}
	}
	return true
}

// Probe authenticated read access without creating orders, transferring funds
// or exposing any of the account's data to the browser or logs.
func (m merchant) probe(ctx context.Context) error {
	switch m.provider {
	case "cardlink":
		var v struct {
			probeErrors
			Success json.RawMessage
			Data    []map[string]json.RawMessage
		}
		if err := m.request(ctx, "bill/search?per_page=1&shop_id="+url.QueryEscape(m.shop), nil, &v); err != nil {
			return err
		}
		if v.clear() && truth(v.Success) && validSearchResults(v.Data) {
			return nil
		}
	case "rollypay":
		var v struct {
			probeErrors
			Items []map[string]json.RawMessage
			Total *int64
		}
		if err := m.request(ctx, "payments?status=created", nil, &v); err != nil {
			return err
		}
		if v.clear() && v.Total != nil && *v.Total >= int64(len(v.Items)) && validSearchResults(v.Items) {
			return nil
		}
	case "cryptobot":
		var v struct {
			probeErrors
			OK     bool
			Result struct {
				ID int64 `json:"app_id"`
			}
		}
		if err := m.request(ctx, "getMe", nil, &v); err != nil {
			return err
		}
		if v.clear() && v.OK && v.Result.ID > 0 {
			return nil
		}
	}
	return errProvider
}
