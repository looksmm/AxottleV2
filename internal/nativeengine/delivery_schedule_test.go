package nativeengine

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2/internal/franchise"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

func TestDeliveryPreparationPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("projects secrets admins admin_projects admin_totp sessions remnawave_connections") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	api := NewAPIPlane(db, NewAgentPlane(db, nil))
	var err error
	api.Secrets, err = secretstore.New(db, strings.Repeat("x", 36))
	if err != nil {
		t.Fatal(err)
	}
	if err = api.franchises().Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	exec(fmt.Sprintf(`INSERT INTO projects(id,name) VALUES ('p','Sandbox');
 INSERT INTO admins(id,username,permissions,is_bootstrap_superuser) VALUES ('a','main','["*"]',true);
 INSERT INTO sessions(id,admin_id,token_hash,expires_at) VALUES('s1','a','%x',now()+interval '1 hour');
 INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted) VALUES ('rw','p','Live','https://panel.example.org/api/','other');
 INSERT INTO franchise_services(id,project_id,revision,draft) VALUES ('new','p',2,'{"Connection":"rw","Domain":"partner.example.org","PartnerDomain":true}')`, sha256.Sum256([]byte("owner"))))
	cfg := subpage.Server{Project: "p", Connection: "rw", Domain: "main.example.org", Target: "11.22.33.44", Origin: "11.22.33.45"}
	proof := "fixture-dns"
	api.delivery.partnerDNS = func([]franchise.Record) franchise.DNSInfo {
		return franchise.DNSInfo{IP: "11.22.33.55", TXT: map[string]string{"new": proof}}
	}
	call := func(action, version string, want int) deliveryTarget {
		t.Helper()
		method := "GET"
		if action != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "/", strings.NewReader(fmt.Sprintf(`{"action":%q,"version":%q,"id":"new"}`, action, version)))
		req.Header.Set("X-Axottle-Project", "p")
		req.Header.Set("Authorization", "Bearer owner")
		w := httptest.NewRecorder()
		api.deliveryControl(w, req, &Operator{ID: "a", Username: "main", IsBootstrapSuperuser: true}, cfg)
		if w.Code != want {
			t.Fatalf("%s got %d want %d", action, w.Code, want)
		}
		if action != "" {
			return deliveryTarget{}
		}
		var data struct {
			Targets []deliveryTarget `json:"targets"`
		}
		if json.Unmarshal(w.Body.Bytes(), &data) != nil || len(data.Targets) != 2 || data.Targets[1].Kind != "draft" {
			t.Fatal("missing draft")
		}
		return data.Targets[1]
	}
	read := func() deliveryTarget { return call("", "", 200) }
	draft := read()
	if !draft.CanSchedule || draft.Scheduled || draft.Auto {
		t.Fatal("unexpected default")
	}
	version := draft.Version
	call("enable", version, 409)
	call("schedule", version, 200)
	if !read().Scheduled {
		t.Fatal("expected waiting state")
	}
	call("schedule", version, 409)
	call("prepare", version, 409)
	call("cancel", version, 200)
	if read().Scheduled {
		t.Fatal("cancel failed")
	}
	call("schedule", version, 200)
	proof = "updated-proof"
	if read().Scheduled {
		t.Fatal("new proof inherited approval")
	}
	call("schedule", version, 409)
	targets, err := api.deliveryTargets(t.Context(), cfg)
	if err != nil || len(targets) != 2 {
		t.Fatal(err)
	}
	old := targets[1]
	call("schedule", old.Version, 200)
	proof = "rotated"
	if id, err := api.claimPreparation(t.Context(), cfg, old); id != "" || err == nil {
		t.Fatal("old worker followed a changed proof")
	}
	proof = "updated-proof"
	exec(`UPDATE franchise_services SET draft=draft||'{"External":"11111111-2222-4333-ba44-555555555555"}'::jsonb WHERE id='new';
 INSERT INTO franchise_claims(resource,service) VALUES ('host:partner.example.org','new'),('external:11111111-2222-4333-ba44-555555555555','new')`)
	if id, err := api.claimPreparation(t.Context(), cfg, old); id != "" || err == nil {
		t.Fatal("worker repeated manual binding")
	}
	exec("DELETE FROM franchise_claims WHERE service='new'; UPDATE franchise_services SET revision=revision+1 WHERE id='new'")
	if id, err := api.claimPreparation(t.Context(), cfg, old); id != "" || err == nil {
		t.Fatal("prepared stale draft")
	}
	if read().Scheduled {
		t.Fatal("edited draft inherited approval")
	}
	targets, err = api.deliveryTargets(t.Context(), cfg)
	if err != nil || len(targets) != 2 {
		t.Fatal(err)
	}
	current := targets[1]
	call("schedule", current.Version, 200)
	if id, err := api.claimPreparation(t.Context(), cfg, current); err != nil || id != "a" {
		t.Fatal("first claim", id, err)
	}
	if !read().Preparing {
		t.Fatal("missing claim")
	}
	peer := NewAPIPlane(db, nil)
	if id, err := peer.claimPreparation(t.Context(), cfg, current); err != nil || id != "" {
		t.Fatal("duplicate claim", id, err)
	}
	call("cancel", current.Version, 409)
	exec("UPDATE system_settings SET updated_at=now()-interval '3 minutes' WHERE key LIKE 'delivery.auto.%'")
	if !read().ScheduleFailed {
		t.Fatal("missing interrupted preparation")
	}
	if id, err := peer.claimPreparation(t.Context(), cfg, current); id != "" || err != nil {
		t.Fatal("interrupted request replayed")
	}
	call("schedule", current.Version, 200)
	exec("UPDATE admins SET is_bootstrap_superuser=false")
	if id, err := api.claimPreparation(t.Context(), cfg, current); err != nil || id != "" {
		t.Fatal("owner permission change ignored")
	}
	if !read().ScheduleFailed {
		t.Fatal("missing revoked owner state")
	}
}
