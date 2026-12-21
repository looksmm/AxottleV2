package nativeengine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
)

type remnaFixture struct {
	agentModeFixture
	nodes atomic.Int32
}

func newRemnaFixture(t *testing.T, override func(*remnaFixture, http.ResponseWriter, *http.Request) bool) *remnaFixture {
	t.Helper()
	f := &remnaFixture{agentModeFixture: newAgentModeFixture(t)}
	for _, table := range []string{"remnawave_connections", "remnawave_nodes_snapshot"} {
		f.exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/nodes" {
			f.nodes.Add(1)
		}
		if override != nil && override(f, w, r) {
			return
		}
		switch r.URL.Path {
		case "/api/nodes":
			fmt.Fprint(w, `{"response":[{"uuid":"new","name":"New","isConnected":true}]}`)
		case "/api/internal-squads":
			fmt.Fprint(w, `{"response":{"internalSquads":[{"uuid":"s","name":"Squad"}]}}`)
		case "/api/config-profiles":
			fmt.Fprint(w, `{"response":{"configProfiles":[]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	if _, err := f.db.Exec(`INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted,status,last_test_at,last_sync_at)
 VALUES('rw','p','Demo',$1,'mock-private','connected',now()-interval '2 hours',now()-interval '2 hours')`, upstream.URL+"/api"); err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE admins SET permissions='["remnawave.manage","remnawave.view","nodes.view"]';
 UPDATE nodes SET connection_id='rw',remnawave_node_id='previous' WHERE id='n';
 INSERT INTO node_current_status(node_id,remnawave_status) VALUES('n','connected');
 INSERT INTO remnawave_nodes_snapshot(id,connection_id,remnawave_node_id,name,status,raw_json,updated_at)
 VALUES('snap','rw','previous','Previous','connected','{"isConnected":true}',now()-interval '2 hours')`)
	return f
}

func (f *remnaFixture) call(method, path string, want int) map[string]any {
	f.Helper()
	req := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader("{}"))
	req.Header.Set(nativeSessionHeader, "mode-session")
	req.Header.Set("X-Axottle-Project", "p")
	w := httptest.NewRecorder()
	var data map[string]any
	if !f.Handle(w, req) || w.Code != want || json.Unmarshal(w.Body.Bytes(), &data) != nil || strings.Contains(w.Body.String(), "mock-private") {
		f.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
	}
	if method == "POST" && (want == 200 || want == 502) && strings.HasPrefix(path, remnaConn) {
		rev, ok := data["revision"].(string)
		if !ok || rev == "" || f.call("GET", remnaConn, 200)["revision"] != rev {
			f.Fatalf("invalid result revision %v", rev)
		}
	}
	return data
}

func (f *remnaFixture) original() {
	f.Helper()
	f.check(`SELECT count(*)=1 AND bool_and(remnawave_node_id='previous' AND status='connected' AND updated_at<now()-interval '1 hour')
 FROM remnawave_nodes_snapshot WHERE connection_id='rw'`)
	f.check(`SELECT remnawave_status='connected' FROM node_current_status WHERE node_id='n'`)
}

const remnaConn = "remnawave/connections/rw"

func TestRemnaSyncPartial(t *testing.T) {
	for _, tc := range []struct {
		name, path, body, cause string
		status                  int
	}{
		{"invalid squads", "/api/internal-squads", `{"response":{"internalSquads":[null]}}`, "remnawave.invalid_response", 200},
		{"duplicate node", "/api/nodes", `{"response":[{"uuid":"a","isConnected":true},{"uuid":"a","isConnected":false}]}`, "remnawave.invalid_response", 200},
		{"invalid state", "/api/nodes", `{"response":[{"uuid":"a","isConnected":"false"}]}`, "remnawave.invalid_response", 200},
		{"invalid profile", "/api/config-profiles", `{"response":{"configProfiles":[{}]}}`, "remnawave.invalid_response", 200},
		{"unavailable", "/api/config-profiles", "mock-private", "remnawave.unavailable", 503},
		{"denied", "/api/internal-squads", "mock-private", "remnawave.unauthorized", 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRemnaFixture(t, func(_ *remnaFixture, w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != tc.path {
					return false
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
				return true
			})
			out := f.call("POST", remnaConn+"/sync", 502)
			f.original()
			if out["ok"] != false || out["status"] != "partial" || out["snapshot_saved"] != false || out["code"] != tc.cause || out["synced_at"] == nil {
				t.Fatal(out)
			}
			f.check("SELECT status='error' AND last_test_at>last_sync_at AND last_sync_at<now()-interval '1 hour' FROM remnawave_connections")
		})
	}
}

func TestRemnaSyncChanged(t *testing.T) {
	for _, tc := range []struct{ path, endpoint string }{
		{remnaConn + "/sync", "/api/config-profiles"},
		{remnaConn + "/test", "/api/internal-squads"},
		{"remnawave/nodes?connection_id=rw", "/api/nodes"},
		{"remnawave/internal-squads?connection_id=rw", "/api/internal-squads"},
		{"remnawave/config-profiles?connection_id=rw", "/api/config-profiles"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			f := newRemnaFixture(t, func(f *remnaFixture, w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == tc.endpoint {
					if _, err := f.db.Exec("UPDATE remnawave_connections SET status='pending',last_test_at=NULL,last_sync_at=NULL,api_token_encrypted='replacement' WHERE id='rw'"); err != nil {
						t.Error(err)
					}
				}
				return false
			})
			method := "GET"
			if strings.HasPrefix(tc.path, remnaConn) {
				method = "POST"
			}
			if doc := f.call(method, tc.path, 409); doc["code"] != "connection.changed" {
				t.Fatal(doc)
			}
			f.original()
			f.check("SELECT status='pending' AND last_test_at IS NULL AND last_sync_at IS NULL FROM remnawave_connections")
		})
	}
}

func TestRemnaCheckTruth(t *testing.T) {
	for _, doc := range []string{
		`{"ok":false,"response":{"internalSquads":[]}}`,
		`{"response":{"internalSquads":[null]}}`,
		`{"response":{"internalSquads":[{"uuid":"x"},{"uuid":"x"}]}}`,
		`{"response":{"internalSquads":[]},"error":"mock-private"}`,
	} {
		f := newRemnaFixture(t, func(f *remnaFixture, w http.ResponseWriter, r *http.Request) bool { fmt.Fprint(w, doc); return true })
		got := f.call("POST", remnaConn+"/test", 200)
		if got["ok"] != false || got["code"] != "remnawave.invalid_response" {
			t.Errorf("unexpected result %+v", got)
		}
		f.check("SELECT status='error' AND last_test_at>last_sync_at FROM remnawave_connections")
		f.original()
	}
}

func TestRemnaSyncComplete(t *testing.T) {
	f := newRemnaFixture(t, nil)
	out := f.call("POST", remnaConn+"/sync", 200)
	if out["ok"] != true || out["nodes_count"] != 1. || out["snapshot_saved"] != true || out["synced_at"] == nil {
		t.Errorf("%v", out)
	}
	f.check("SELECT count(*)=1 AND bool_and(remnawave_node_id='new') FROM remnawave_nodes_snapshot")
	f.check("SELECT remnawave_status='unknown' FROM node_current_status WHERE node_id='n'")
	f.check("SELECT status='connected' AND last_test_at=last_sync_at FROM remnawave_connections")
	f.call("GET", "remnawave/nodes", 200)
	if n := f.nodes.Load(); n != 1 {
		t.Errorf("%d upstream requests after successful sync", n)
	}
}

func TestRemnaSyncRollback(t *testing.T) {
	f := newRemnaFixture(t, nil)
	f.exec("ALTER TABLE remnawave_connections ADD CONSTRAINT refuse_status CHECK(last_sync_at<now()-interval '1 hour')")
	f.call("POST", remnaConn+"/sync", 500)
	f.original()
}

func TestRemnaNodeListRefresh(t *testing.T) {
	f := newRemnaFixture(t, nil)
	const route = "remnawave/nodes?connection_id=rw"
	for range 4 {
		f.call("GET", route, 200)
	}
	if n := f.nodes.Load(); n != 1 {
		t.Errorf("%d upstream requests for one list", n)
	}
	f.exec("UPDATE remnawave_connections SET name='Updated'")
	f.call("GET", route, 200)
	if n := f.nodes.Load(); n != 2 {
		t.Errorf("revision change did not invalidate the cache, total requests %d", n)
	}
	f.exec("UPDATE admins SET permissions='[]'")
	f.call("GET", route, 403)
}

func TestRemnaStatusRefresh(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	f := newRemnaFixture(t, func(_ *remnaFixture, w http.ResponseWriter, r *http.Request) bool {
		if !fail.Load() {
			return false
		}
		fmt.Fprint(w, `{"response":[null]}`)
		return true
	})
	bad := f.call("POST", "nodes/status-refresh", 502)
	if bad["ok"] != false || bad["snapshot_saved"] != false || bad["code"] != "remnawave.invalid_response" {
		t.Fatal(bad)
	}
	f.original()
	fail.Store(false)
	good := f.call("POST", "nodes/status-refresh", 200)
	if good["ok"] != true || good["synced_nodes"] != 1. {
		t.Fatal(good)
	}
	f.check("SELECT count(*)=1 AND bool_and(remnawave_node_id='new') FROM remnawave_nodes_snapshot")
	f.call("GET", "remnawave/nodes", 200)
	if n := f.nodes.Load(); n != 2 {
		t.Errorf("%d upstream requests, expected one retry", n)
	}
}

func TestRemnaReadBounds(t *testing.T) {
	for _, doc := range []string{
		`{"response":[],"total":1}`,
		`{"response":[{"uuid":"n","isConnected":false,"isDisabled":"true"}]}`,
		`{"response":[],"success":false}`,
		`{"response":[{"uuid":null,"isConnected":true}]}`,
		`{"response":[]}` + strings.Repeat(" ", (4<<20)-len(`{"response":[]}`)) + "!",
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, doc) }))
		items, code := fetchRemnaItems(t.Context(), server.URL, "mock-private", remnaNodes)
		server.Close()
		if code != remnaInvalid || items != nil {
			t.Fatalf("unexpected result for %.40s: %v %v", doc, items, code)
		}
	}
}

func TestRemnaConcurrentReads(t *testing.T) {
	f := newRemnaFixture(t, func(_ *remnaFixture, w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") != "Bearer mock-private" {
			t.Error("wrong credential")
			w.WriteHeader(401)
			return true
		}
		return false
	})
	f.exec("CREATE TABLE secrets (LIKE public.secrets INCLUDING ALL)")
	vault, err := secretstore.New(f.db, randomHex(24))
	if err != nil {
		t.Fatal(err)
	}
	f.Secrets = vault
	if err := vault.MigrateRemnawave(t.Context(), f.db); err != nil {
		t.Fatal(err)
	}
	f.call("POST", remnaConn+"/test", 200)
	const readers = 8
	start := make(chan struct{})
	result := make(chan int, readers)
	for range readers {
		go func() {
			<-start
			req := httptest.NewRequest("GET", "/api/v1/remnawave/nodes", nil)
			req.Header.Set(nativeSessionHeader, "mode-session")
			req.Header.Set("X-Axottle-Project", "p")
			w := httptest.NewRecorder()
			f.Handle(w, req)
			result <- w.Code
		}()
	}
	close(start)
	for range readers {
		if code := <-result; code != 200 {
			t.Errorf("list HTTP %d", code)
		}
	}
	if n := f.nodes.Load(); n != 1 {
		t.Errorf("%d requests for %d readers", n, readers)
	}
	f.call("POST", remnaConn+"/sync", 200)
	if n := f.nodes.Load(); n != 2 {
		t.Errorf("forced sync used cached result, total requests %d", n)
	}
}
