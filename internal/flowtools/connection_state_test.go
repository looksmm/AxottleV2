package flowtools

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/looksmm/AxottleV2/internal/nativeengine"
	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
)

func TestRemnawaveSavedConnectionState(t *testing.T) {
	db := engineFixture(t, "remnawave_connections remnawave_runtimes secrets")
	api := nativeengine.NewAPIPlane(db, nil)
	var err error
	api.Secrets, err = secretstore.New(db, "test-connection-state-local-only-fixture")
	if err != nil {
		t.Fatal(err)
	}
	call := removalAPI(t, api)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			http.Error(w, "auth", 401)
			return
		}
		switch r.URL.Path {
		case "/malformed/api/internal-squads":
			fmt.Fprint(w, `{"response":{}}`)
		case "/old/api/internal-squads":
			// Simulate a concurrent edit while the HTTP check is in flight.
			if _, err := db.Exec("UPDATE remnawave_connections SET status='pending',last_test_at=NULL,api_url='https://new.example' WHERE id='local'"); err != nil {
				t.Error(err)
			}
			fmt.Fprint(w, `{"response":{"internalSquads":[]}}`)
		case "/good/api/internal-squads":
			fmt.Fprint(w, `{"response":{"internalSquads":[]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	fixtureSQL(t, db, `INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted,status)
 VALUES('local','project','Local',$1,'fixture','connected')`, server.URL+"/good")
	const conn = "remnawave/connections/local"
	check := func(expected string) {
		t.Helper()
		for _, path := range []string{conn, conn + "/runtime"} {
			if s := call("GET", path, "", 200)["status"]; s != expected {
				t.Fatalf("%s status %v, want %s", path, s, expected)
			}
		}
	}
	check("pending")
	call("POST", conn+"/test", "{}", 200)
	check("connected")
	call("PATCH", conn, `{"name":"new name"}`, 200)
	check("connected")
	call("PATCH", conn, `{"api_url":"https://new.example"}`, 400)
	check("connected")
	call("PATCH", conn, fmt.Sprintf(`{"api_url":"%s/malformed","api_token":"fixture"}`, server.URL), 200)
	check("pending")
	if call("POST", conn+"/test", "{}", 200)["ok"] != false {
		t.Fatal("unrelated JSON passed the API check")
	}
	check("error")
	call("POST", conn+"/test", fmt.Sprintf(`{"api_url":"%s/good","api_token":"fixture"}`, server.URL), 200)
	check("error")
	call("PATCH", conn, fmt.Sprintf(`{"api_url":"%s/old","api_token":"fixture"}`, server.URL), 200)
	call("POST", conn+"/test", "{}", 409)
	check("pending")
	call("POST", conn+"/test", `{"connection_id":"other"}`, 400)
	call("POST", conn+"/test", `{"api_url":"https://other.invalid"}`, 400)
}

func TestConnectionDependencies(t *testing.T) {
	db := engineFixture(t, removalTables+" secrets remnawave_nodes_snapshot remnawave_user_sync subscription_page_instances core_flow_system_squads health_service_users axottle_fork_xray_points franchise_services remnawave_backup_profiles")
	api := nativeengine.NewAPIPlane(db, nil)
	call := removalAPI(t, api)
	fixtureSQL(t, db, `INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted,status)
 VALUES('local','project','Local','https://local.example','fixture','pending')`)
	const base = "remnawave/connections/local"
	const overview = base + "/overview"
	fixtureSQL(t, db, `UPDATE admins SET permissions='["remnawave.view"]' WHERE id='operator'`)
	if readOnly := call("GET", overview, "", 200); readOnly["can_remove"] != false {
		t.Fatal(readOnly)
	}
	call("POST", base+"/test", "{}", 403)
	call("DELETE", base, "", 403)
	req := fixtureRequest("GET", overview, "")
	req.Header.Set("X-Axottle-Project", "different")
	recorder := httptest.NewRecorder()
	if !api.Handle(recorder, req) || recorder.Code != 404 {
		t.Fatal("cross-project overview", recorder.Code)
	}
	fixtureSQL(t, db, `UPDATE admins SET permissions='["global.admin"]' WHERE id='operator'`)
	first := call("GET", overview, "", 200)
	if first["can_remove"] != true {
		t.Fatal(first)
	}
	drop := base + "?revision=" + first["revision"].(string)
	call("DELETE", base, "", 409)
	fixtureSQL(t, db, `INSERT INTO nodes(id,project_id,name,ip,connection_id) VALUES('n','project','A','192.0.2.1','local')`)
	if call("GET", overview, "", 200)["can_remove"] != false {
		t.Fatal("bound connection removable")
	}
	call("DELETE", drop, "", 409)
	fixtureSQL(t, db, `DELETE FROM nodes WHERE id='n'; UPDATE remnawave_connections SET name='Renamed' WHERE id='local'`)
	call("DELETE", drop, "", 409)
	next := call("GET", overview, "", 200)
	call("DELETE", base+"?revision="+next["revision"].(string), "", 200)
	call("GET", overview, "", 404)
}
