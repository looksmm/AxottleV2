package nativeengine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestDefaultPrimaryRequest(t *testing.T) {
	q := setupRequest{setupSSH: setupSSH{IP: "1.2.3.4", Port: 22}, Name: "Test", DNS: "manual", Cert: "none", Mode: "create_new", Conn: "conn", NodePort: 3000}
	manual := q
	manual.Profile = "manual"
	if !manual.normalize() || !manual.valid() || manual.Primary || !(&setupJob{q: manual}).deferred() {
		t.Fatal("manual standby lost")
	}
	if !q.normalize() || !q.valid() || !q.Primary {
		t.Fatal("no starter selected")
	}
	for _, edit := range []func(*setupRequest){
		func(x *setupRequest) { x.Port = 1234 }, func(x *setupRequest) { x.NodePort = 1234 },
		func(x *setupRequest) { x.Profile = "custom" }, func(x *setupRequest) { x.Inbounds = []string{"other"} },
		func(x *setupRequest) { x.Mode = "attach_existing"; x.Node = "other" },
	} {
		x := q
		edit(&x)
		if x.valid() {
			t.Fatal("accepted conflicting primary selection")
		}
	}
}

func TestPrimaryRegistration(t *testing.T) {
	db, _ := abuseTestDB(t)
	var mu sync.Mutex
	var config map[string]any
	var tag string
	var writes int
	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var response any
		switch r.Method + " " + r.URL.Path {
		case "POST /api/config-profiles":
			var payload struct {
				Name   string
				Config map[string]any
			}
			if json.NewDecoder(r.Body).Decode(&payload) != nil || payload.Name != primaryName {
				t.Error("wrong config")
				http.Error(w, "bad config", 400)
				return
			}
			config = payload.Config
			tag = config["inbounds"].([]any)[0].(map[string]any)["tag"].(string)
			writes++
			// A proxy can lose the response after a successful insert.
			http.Error(w, "lost", 502)
			return
		case "GET /api/config-profiles":
			rows := []any{map[string]any{"name": "unrelated", "uuid": "manual"}}
			if config != nil {
				rows = append(rows, map[string]any{"name": primaryName, "uuid": "primary"})
			}
			response = map[string]any{"configProfiles": rows}
		case "GET /api/config-profiles/primary":
			cfg := config
			if mode == "external" {
				cfg = starterConfig(tag)
				cfg["inbounds"].([]any)[0].(map[string]any)["listen"] = "0.0.0.0"
			}
			response = map[string]any{"name": primaryName, "uuid": "primary", "config": cfg, "inbounds": []any{map[string]string{"uuid": "local", "tag": tag}}}
		case "GET /api/hosts":
			response = []any{}
			if mode == "host" {
				response = []any{map[string]any{"inbound": map[string]string{"configProfileInboundUuid": "local"}}}
			}
		case "GET /api/internal-squads":
			refs := []any{}
			if mode == "squad" {
				refs = append(refs, map[string]string{"uuid": "local"})
			}
			response = map[string]any{"internalSquads": []any{map[string]any{"uuid": "test", "inbounds": refs}}}
		default:
			t.Error(r.Method, r.URL.Path)
			http.Error(w, "unexpected", 400)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"response": response})
	}))
	defer srv.Close()
	job := func(standby bool) *setupJob {
		return &setupJob{api: &APIPlane{db: db, install: &nodeInstaller{rw: srv.Client()}}, panel: srv.URL + "/api", q: setupRequest{Mode: "create_new", Primary: true, Standby: standby, UFW: true}}
	}
	for _, standby := range []bool{false, true, false} {
		j := job(standby)
		if e := j.preparePrimary(t.Context()); e != nil {
			t.Fatal(e)
		}
		if j.q.Profile != "primary" || len(j.ports) != 0 || j.deferred() != standby || !standby && (len(j.q.Inbounds) != 1 || j.q.Inbounds[0] != "local") {
			t.Fatal("wrong selection or public firewall change")
		}
	}
	for _, scenario := range []string{"external", "host", "squad"} {
		mu.Lock()
		mode = scenario
		mu.Unlock()
		if e := job(false).preparePrimary(t.Context()); e != errManualPrimary {
			t.Fatalf("%s: %v", scenario, e)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if writes != 1 {
		t.Fatalf("created %d profiles", writes)
	}
}
