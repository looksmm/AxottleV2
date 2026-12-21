package remnapage

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fixtureRead func(*http.Request) (*http.Response, error)

func (f fixtureRead) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func deliveryFixture(t *testing.T, data map[string]any) Client {
	previous := client
	t.Cleanup(func() { client = previous })
	client = &http.Client{Transport: fixtureRead(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Host != "panel.example.org" || r.Header.Get("Authorization") != "Bearer fixture" || r.URL.RawQuery != "" {
			t.Fatal("unexpected diagnostic request")
		}
		v, ok := data[r.URL.Path]
		if !ok {
			t.Fatalf("unexpected resource %s", r.URL.Path)
		}
		rec := httptest.NewRecorder()
		if v == nil {
			rec.WriteHeader(403)
		} else {
			json.NewEncoder(rec).Encode(Object{"response": v})
		}
		return rec.Result(), nil
	})}
	return Client{Base: "https://panel.example.org/api", Token: "fixture"}
}

func TestDeliverySettings(t *testing.T) {
	const squad = "11111111-1111-1111-1111-111111111111"
	group := Object{"uuid": squad, "subpageConfigUuid": defaultID, "subscriptionSettings": Object{"isShowCustomRemarks": false}, "customRemarks": Object{"expiredUsers": []string{"Partner renewal"}}}
	data := map[string]any{"/api/subscription-page-configs": Object{"configs": []Page{{ID: defaultID}}},
		"/api/system/metadata":       Object{"version": "3.4.11"},
		"/api/subscription-settings": Object{"isShowCustomRemarks": true, "customRemarks": Object{"expiredUsers": []string{"Renew now"}, "limitedUsers": []string{" "}, "disabledUsers": []string{"Disabled"}}},
		"/api/external-squads":       Object{"externalSquads": []Object{group}}}
	c := deliveryFixture(t, data)
	main := c.Delivery(t.Context(), "", "")
	if main.Pages == nil || *main.Pages != 1 || main.Version != "3.4.11" || main.Custom == nil || !*main.Custom || main.Remarks["LIMITED"] || !main.Remarks["EXPIRED"] || !main.Remarks["DISABLED"] || main.Squad != "" {
		t.Fatal(main)
	}
	partner := c.Delivery(t.Context(), squad, defaultID)
	if partner.Custom == nil || *partner.Custom || !partner.Override || partner.Squad != "linked" || partner.Remarks["DISABLED"] || len(partner.Messages("EXPIRED")) != 1 || partner.Messages("EXPIRED")[0] != "Partner renewal" {
		t.Fatal(partner)
	}
	body, _ := json.Marshal(partner)
	if strings.Contains(string(body), "Partner renewal") || strings.Contains(string(body), squad) {
		t.Fatal("private text or UUID exposed")
	}
	group["subpageConfigUuid"] = ""
	if c.Delivery(t.Context(), squad, defaultID).Squad != "changed" || c.Delivery(t.Context(), squad, "").Squad != "default" {
		t.Fatal("wrong page binding")
	}
	data["/api/subscription-settings"], data["/api/external-squads"], data["/api/system/metadata"] = nil, nil, nil
	limited := c.Delivery(t.Context(), squad, defaultID)
	if limited.Squad != "unknown" || limited.Pages == nil || *limited.Pages != 1 || limited.Version != "" || limited.Custom != nil || len(limited.Remarks) != 0 {
		t.Fatal("restricted API was treated as a successful read")
	}
}

func TestDeliveryAccountScope(t *testing.T) {
	const base = "https://sub.example.org/sub/"
	record := Object{"username": "fixture", "shortUuid": "sample", "subscriptionUrl": base + "sample", "status": "ACTIVE", "hwidDeviceLimit": 0, "externalSquadUuid": "squad"}
	c := deliveryFixture(t, map[string]any{"/api/users/by-username/fixture": record})
	if short, status := c.ProbeAccount(t.Context(), "fixture", "squad", base); short != "sample" || status != "ACTIVE" {
		t.Fatal("dedicated account rejected")
	}
	if short, _ := c.ProbeAccount(t.Context(), "../fixture", "squad", base); short != "" {
		t.Fatal("unexpected account path")
	}
	for k, v := range (Object{"username": "wrong", "shortUuid": "bad/path", "subscriptionUrl": "https://other.example.org/sub/sample", "status": "unknown", "hwidDeviceLimit": 1, "externalSquadUuid": "other"}) {
		old := record[k]
		record[k] = v
		if short, _ := c.ProbeAccount(t.Context(), "fixture", "squad", base); short != "" {
			t.Fatalf("accepted invalid %s", k)
		}
		record[k] = old
	}
}
