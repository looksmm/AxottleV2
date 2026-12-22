package remnapage

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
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

func TestEffectiveSubscriptionRemarks(t *testing.T) {
	const squad = "11111111-1111-1111-1111-111111111111"
	group := Object{"uuid": squad, "subpageConfigUuid": defaultID}
	global := Object{
		"isShowCustomRemarks": true,
		"customRemarks": Object{
			"expiredUsers":  []string{"Expired", "Renew now"},
			"limitedUsers":  []string{"Limit reached"},
			"disabledUsers": []string{"Disabled"},
		},
	}
	data := map[string]any{
		"/api/subscription-page-configs": Object{"configs": []Page{{ID: defaultID}}},
		"/api/system/metadata":           Object{"version": "3.4.5"},
		"/api/subscription-settings":     global,
		"/api/external-squads":           Object{"externalSquads": []Object{group}},
	}
	c := deliveryFixture(t, data)
	read := func() DeliverySettings { return c.Delivery(t.Context(), squad, defaultID) }
	// Remnawave treats an empty squad override as inheritance. The switch
	// can change independently of the entire customRemarks object.
	group["customRemarks"] = Object{}
	group["subscriptionSettings"] = Object{"isShowCustomRemarks": false}
	if d := read(); d.Custom == nil || *d.Custom || !slices.Equal(d.Messages("EXPIRED"), []string{"Expired", "Renew now"}) {
		t.Fatal("global texts or squad switch lost")
	}
	group["subscriptionSettings"] = nil
	group["customRemarks"] = Object{
		"expiredUsers": []string{" Partner expiry ", "Renew now"},
		"limitedUsers": []string{"Limit reached", "   "},
	}
	d := read()
	if d.Custom == nil || !*d.Custom || !d.Override || !d.Remarks["EXPIRED"] ||
		!slices.Equal(d.Messages("EXPIRED"), []string{" Partner expiry ", "Renew now"}) {
		t.Fatal("effective remarks lost whitespace, order or inherited switch")
	}
	for _, status := range []string{"LIMITED", "DISABLED"} {
		if ok, known := d.Remarks[status]; !known || ok || len(d.Messages(status)) != 0 {
			t.Fatalf("%s: incomplete override was inherited or shortened", status)
		}
	}
	// Unavailable settings are distinct from a known, incomplete set.
	data["/api/subscription-settings"] = nil
	group["customRemarks"] = nil
	if d := read(); d.Custom != nil || len(d.Remarks) != 0 {
		t.Fatal("missing permission reported as empty status text")
	}
}

func TestPinnedProbe(t *testing.T) {
	const base = "https://main.example.org/sub/"
	record := Object{"id": 12, "username": "fixture", "shortUuid": "sample", "subscriptionUrl": base + "sample", "status": "ACTIVE", "hwidDeviceLimit": 0, "externalSquadUuid": "squad", "tag": "AXOTTLE_PROBE"}
	c := deliveryFixture(t, map[string]any{"/api/users/by-username/fixture": record})
	id, err := c.IdentifyProbe(t.Context(), "fixture", "squad", base)
	if err != nil || id == "" {
		t.Fatal("failed to pin the fixture", err)
	}
	for _, status := range []string{"ACTIVE", "EXPIRED", "DISABLED", "LIMITED"} {
		record["status"] = status
		if short, got := c.PinnedProbe(t.Context(), "fixture", "squad", base, id); short != "sample" || got != status {
			t.Fatal("incorrect state", status)
		}
	}
	for k, v := range (Object{"tag": "CUSTOMER", "id": 13, "externalSquadUuid": "other", "hwidDeviceLimit": nil, "subscriptionUrl": base + "different"}) {
		saved := record[k]
		record[k] = v
		if short, _ := c.PinnedProbe(t.Context(), "fixture", "squad", base, id); short != "" {
			t.Fatal("probe survived a changed", k)
		}
		record[k] = saved
	}
}
