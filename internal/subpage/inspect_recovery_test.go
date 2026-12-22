package subpage

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/looksmm/AxottleV2/internal/remnapage"
)

func (f *deliveryFixture) inspectPartner() Inspection {
	server := Server{
		Project: "p", Connection: "c", Domain: "sub.example.org", Prefix: "sub", CheckOnly: true,
		PartnerProbes: &map[string]string{testPartner: testProbe},
	}
	client := remnapage.Client{Base: "https://api.example.org", Token: "core-fixture"}
	verified := true
	return server.Inspect(f.t.Context(), client, testPartner, testSquad, testPage, &verified, true)
}

// The branded browser page reads the current account from the API, but an
// app refreshing the same link can still receive the previous profile.
func TestInspectionGatewayReactivation(t *testing.T) {
	f := &deliveryFixture{t: t, template: deliveryTemplate(t), branded: true, restricted: true}
	f.setup()
	var cached string
	http.DefaultTransport = inspectTransport(func(r *http.Request) (*http.Response, error) {
		if cached != "" && r.URL.Host == "page.example.org" {
			old := *f
			old.status = cached
			return old.origin(r)
		}
		return f.origin(r)
	})
	check := func(status, stale, direct, public string) {
		t.Helper()
		f.status, cached = status, stale
		assertPrivateInspection(t, f.inspectPartner(), status, Responses{Browser: "matched", Client: direct}, Responses{Browser: "matched", Client: public})
	}
	for _, status := range []string{"EXPIRED", "LIMITED", "DISABLED"} {
		check(status, "", "remarks", "remarks")
		check("ACTIVE", status, "endpoints", "placeholder")
		check("ACTIVE", "", "endpoints", "endpoints")
	}
}

// An incomplete group override cannot be filled with global messages. After
// the override is cleared, those same messages are valid again on both paths.
func TestInspectionGatewayRemarkInheritance(t *testing.T) {
	f := &deliveryFixture{t: t, template: deliveryTemplate(t), status: "LIMITED", xray: true}
	f.setup()
	override := map[string][]string{"expiredUsers": {"notice-EXPIRED"}}
	http.DefaultTransport = inspectTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.example.org" || r.Header.Get("Authorization") != "Bearer core-fixture" {
			return f.origin(r)
		}
		var body any
		switch r.URL.Path {
		case "/api/subscription-settings":
			body = map[string]any{"isShowCustomRemarks": true, "customRemarks": map[string][]string{"limitedUsers": {"notice-LIMITED"}}}
		case "/api/external-squads":
			body = map[string]any{"externalSquads": []map[string]any{{
				"uuid": testSquad, "subpageConfigUuid": testPage, "customRemarks": override,
			}}}
		default:
			return f.origin(r)
		}
		w := httptest.NewRecorder()
		if err := json.NewEncoder(w).Encode(map[string]any{"response": body}); err != nil {
			t.Fatal(err)
		}
		return w.Result(), nil
	})
	check := func(want string, overridden, configured bool) {
		t.Helper()
		d := f.inspectPartner()
		if ok, known := d.Settings.Remarks["LIMITED"]; !known || ok != configured || d.Settings.Override != overridden || d.Settings.Squad != "linked" {
			t.Fatal("wrong effective group settings")
		}
		expected := Responses{Browser: "matched", Client: want}
		if d.Status != "LIMITED" || d.Public == nil || *d.Public != expected || d.Direct == nil || *d.Direct != expected {
			t.Fatalf("expected %s for both paths", want)
		}
	}
	check("placeholder", true, false)
	override["limitedUsers"] = []string{"different partner message"}
	check("placeholder", true, true)
	clear(override)
	check("remarks", false, true)
}
