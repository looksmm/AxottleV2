package nativeengine

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2-engine/runtime/subpool"
)

func TestSubscriptionGatewayPostgres(t *testing.T) {
	db, exec, api, peer, _, _, _ := subscriptionFixture(t)
	var err error
	api.Secrets, err = secretstore.New(db, strings.Repeat("x", 36))
	if err != nil {
		t.Fatal(err)
	}
	api.agents.Secrets, peer.Secrets = api.Secrets, api.Secrets
	t.Setenv("AXOTTLE_PUBLIC_URL", "https://core.example.org")
	t.Setenv("AXOTTLE_FRANCHISE_EDGE", t.TempDir()+"/absent")
	t.Setenv("AXOTTLE_FRANCHISE_EDGES", t.TempDir()+"/absent")
	const host = "draft.example.org"
	exec(`CREATE TABLE franchise_partner_domains(host text PRIMARY KEY,service text,squad text,expires timestamptz NOT NULL);
 UPDATE nodes SET node_type='subscription',runtime_mode='subscription_page',connection_id='rw',domain='sub.example.org' WHERE id='n';
 INSERT INTO franchise_services(id,project_id,revision,draft) VALUES('shop','p',3,'{"Name":"Shop","Connection":"rw","Domain":"draft.example.org","PartnerDomain":true}');
 INSERT INTO system_settings(key,value_json) VALUES ('delivery.domain.v1.draft.example.org','{"domain":"draft.example.org","node":"n","project":"p","connection":"rw","ip":"11.22.33.44","txt":"proof1"}')`)
	pool := func(user string, cmd *poolRequest, want int) poolView {
		t.Helper()
		method, body := "GET", ""
		if cmd != nil {
			method = "POST"
			raw, _ := json.Marshal(cmd)
			body = string(raw)
		}
		r := httptest.NewRequest(method, "/api/v1/subscription-page/server?connection_id=rw&view=pool", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+user)
		r.Header.Set("X-Axottle-Project", "p")
		w := httptest.NewRecorder()
		var got poolView
		if !api.Handle(w, r) || w.Code != want || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("%s status %d want %d", method, w.Code, want)
		}
		return got
	}
	get := func() poolView { return pool("owner", nil, 200) }
	request := func() *poolRequest { return &poolRequest{"gateway", "n", host, get().Revision} }
	if get().domain(host).GatewayAction != "update_agent" {
		t.Fatal("missing update hint")
	}
	pool("owner", request(), 409)
	exec(`UPDATE agents SET capabilities_json=capabilities_json||'{"subscription_gateway":true}'::jsonb`)
	if get().domain(host).GatewayAction != "update_agent" {
		t.Fatal("old installer accepted")
	}
	exec(`UPDATE agents SET capabilities_json=capabilities_json||'{"subscription_gateway_update":true}'::jsonb`)
	if get().domain(host).GatewayAction != "install" {
		t.Fatal("missing gateway setup action")
	}
	agent := func(method, path, data string, want int) leasedTaskEnvelope {
		t.Helper()
		r := httptest.NewRequest(method, "/agent/v1/tasks/"+path, strings.NewReader(data))
		r.Header.Set("Authorization", "Bearer "+agentToken)
		w := httptest.NewRecorder()
		var task leasedTaskEnvelope
		if !peer.Handle(w, r) || w.Code != want {
			t.Fatalf("agent %s status %d want %d", method, w.Code, want)
		}
		if method == "GET" && want == 200 && (json.Unmarshal(w.Body.Bytes(), &task) != nil || w.Header().Get("Cache-Control") != "private, no-store") {
			t.Fatal("bad task envelope")
		}
		return task
	}
	poll := func(want int) leasedTaskEnvelope { return agent("GET", "poll?wait=0", "", want) }
	report := func(id, state string, want int) {
		agent("POST", id+"/result", `{"status":"succeeded","result":{"Domain":"sub.example.org","Target":"11.22.33.44","Origin":"11.22.33.45","Prefix":"sub","Gateway":"`+state+`","Ignored":"never-store"}}`, want)
	}
	const extra = "spare.example.org"
	pool("owner", &poolRequest{"add", "n", extra, get().Revision}, 200)
	if d := get().domain(extra); d.GatewayAction != "install" || d.TXT != "" || !d.Remove {
		t.Fatal("a second name must support preparation before franchise selection", d)
	}
	pool("owner", &poolRequest{"gateway", "n", extra, get().Revision}, 200)
	exec(`INSERT INTO franchise_services(id,project_id,revision,draft)
 VALUES('other','p',1,'{"Name":"Other","Connection":"rw","Domain":"spare.example.org"}')`)
	poll(204)
	pool("owner", &poolRequest{"remove", "n", extra, get().Revision}, 409)
	exec("DELETE FROM franchise_services WHERE id='other'")
	cmd := request()
	pool("staff", cmd, 403)
	pool("owner", cmd, 200)
	pool("owner", cmd, 409)
	if d := get().domain(host); d.GatewayAction != "running" || d.TXT != "" {
		t.Fatal("premature DNS")
	}
	exec(`UPDATE system_settings SET value_json=value_json||'{"txt":"proof2"}' WHERE key='delivery.domain.v1.draft.example.org'`)
	poll(204)
	if get().domain(host).GatewayAction != "failed" {
		t.Fatal("stale job not canceled")
	}
	pool("owner", request(), 200)
	start := poll(200)
	var data map[string]string
	if start.Kind != gatewayInstall || json.Unmarshal(start.Payload, &data) != nil || len(data["Key"]) != 64 || data["Token"] != "" || data["CoreURL"] != "https://core.example.org" {
		t.Fatal("bad installation envelope")
	}
	report(start.ID, "running", 200)
	poll(204)
	exec(`UPDATE agent_tasks SET created_at=created_at-interval '6 seconds'`)
	check := poll(200)
	var fields map[string]string
	if check.Kind != gatewayCheck || json.Unmarshal(check.Payload, &fields) != nil || fields["Key"] != "" || fields["KeySHA256"] != fmt.Sprintf("%x", sha256.Sum256([]byte(data["Key"]))) {
		t.Fatal("bad check envelope")
	}
	if get().domain(host).TXT != "" {
		t.Fatal("exposed before health check")
	}
	report(check.ID, "ready", 200)
	report(check.ID, "ready", 410)
	if d := get().domain(host); d.TXT != "proof2" || d.GatewayAction != "" || d.State != "dns" {
		t.Fatal("DNS missing after checks", d.State, d.GatewayAction)
	}
	pool("owner", request(), 409)
	if d := get().domain(extra); d.TXT == "" || d.State != "dns" || !d.Remove {
		t.Fatal("secondary name unavailable", d)
	}
	pool("owner", &poolRequest{"remove", "n", extra, get().Revision}, 200)
	if v := get(); v.node("n").Domain != "sub.example.org" || v.domain(extra).Domain != "" || v.domain(host).TXT != "proof2" {
		t.Fatal("removal affected another assignment")
	}
	var leaked bool
	if err = db.QueryRow(`SELECT EXISTS(SELECT FROM agent_tasks t WHERE position($1 in row_to_json(t)::text)>0 OR position('never-store' in row_to_json(t)::text)>0)`, data["Key"]).Scan(&leaked); err != nil || leaked {
		t.Fatal("private fields in tasks", err)
	}
	records, err := subpool.ManagedGateways(t.Context(), api.Secrets)
	if err != nil || len(records) != 1 || !records[0].Active {
		t.Fatal("activation missing")
	}

	// Existing gateways can be maintained without a free draft or a DNS change.
	refresh := func() *poolRequest { return &poolRequest{"gateway_update", "n", "sub.example.org", get().Revision} }
	if get().node("n").GatewayMaintenance != "ready" {
		t.Fatal("missing maintenance action", get().node("n").GatewayMaintenance)
	}
	pool("staff", refresh(), 403)
	pool("owner", refresh(), 200)
	start = poll(200)
	var update map[string]string
	if json.Unmarshal(start.Payload, &update) != nil || update["Key"] != data["Key"] || update["PreviousSHA256"] != "" {
		t.Fatal("update changed binding")
	}
	if d := get().domain(host); d.TXT != "proof2" {
		t.Fatal("update withdrew DNS")
	}
	report(start.ID, "ready", 200)
	stale := refresh()
	exec("UPDATE agents SET enrolled_at=now()-interval '2 seconds',last_heartbeat_at=now()")
	pool("owner", stale, 409)
	if get().node("n").GatewayMaintenance != "rebind" {
		t.Fatal("missing rebind action")
	}
	pool("owner", refresh(), 200)
	start = poll(200)
	var rotate map[string]string
	if json.Unmarshal(start.Payload, &rotate) != nil || rotate["Key"] == data["Key"] || rotate["PreviousSHA256"] != fields["KeySHA256"] {
		t.Fatal("incorrect re-registration")
	}
	report(start.ID, "ready", 200)
	if d := get().domain(host); d.TXT != "proof2" {
		t.Fatal("lost DNS after re-registration")
	}
}
