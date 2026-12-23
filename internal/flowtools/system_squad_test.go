package flowtools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/flowstore"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

func TestSystemLifecycle(t *testing.T) {
	db := engineFixture(t, "connection_bundles remnawave_connections service_identities")
	fixtureSQL(t, db, `insert into remnawave_connections(id,name,api_url,api_token_encrypted,project_id) values ('c','panel','https://invalid.invalid','mock','project');
 insert into connection_bundles(id,project_id,name) values('11111111-flow','project','one'),('22222222-flow','project','two')`)
	ctx := t.Context()
	const first, second = "11111111-flow", "22222222-flow"
	const in1, in2 = "aaaaaaaa-2222-4333-8444-555555555555", "bbbbbbbb-2222-4333-8444-555555555555"
	ref := remnaSquadRef{UUID: testServiceSquad, Name: flowconfig.SystemSquad}
	var lock sync.Mutex
	users := map[string]systemUser{}
	ids := []string{}
	created, patched := 0, 0
	var foreign, extra, badID, ignored bool
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lock.Lock()
		defer lock.Unlock()
		var body any
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/users/by-username/") && r.Method == "GET":
			user, ok := users[strings.TrimPrefix(r.URL.Path, "/api/users/by-username/")]
			if !ok {
				http.Error(w, `{"errorCode":"A063"}`, 404)
				return
			}
			if badID {
				user.ID++
			}
			body = user
		case r.URL.Path == "/api/internal-squads" && r.Method == "POST":
			var s struct {
				Name     string
				Inbounds []string
			}
			if json.NewDecoder(r.Body).Decode(&s) != nil || s.Name != "System" || s.Inbounds == nil || len(s.Inbounds) > 0 {
				t.Error("wrong squad")
			}
			created++
			body = ref
		case r.URL.Path == "/api/internal-squads/"+testServiceSquad && r.Method == "GET":
			count := len(users)
			if foreign {
				count++
			}
			rows := []remnaInboundRef{}
			for _, id := range ids {
				rows = append(rows, remnaInboundRef{Tag: "exit-test-direct", UUID: id})
			}
			if extra {
				rows = append(rows, remnaInboundRef{Tag: "exit-test-client-xhttp-direct", UUID: testServiceID})
			}
			body = map[string]any{"uuid": ref.UUID, "name": ref.Name, "inbounds": rows, "info": map[string]int{"membersCount": count}}
		case r.URL.Path == "/api/users" && r.Method == "POST":
			var req struct {
				Username             string
				ActiveInternalSquads []string
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || !slices.Equal(req.ActiveInternalSquads, []string{ref.UUID}) {
				t.Error("wrong user access")
			}
			id := int64(len(users) + 1)
			u := systemUser{Username: req.Username, Status: "ACTIVE", ID: id, VlessUUID: fmt.Sprintf("aaaaaaaa-2222-4333-8444-%012d", id), ActiveInternalSquads: []remnaSquadRef{ref}, ExpireAt: time.Now().Add(time.Hour)}
			users[req.Username] = u
			body = u
		case r.URL.Path == "/api/internal-squads" && r.Method == "PATCH":
			var req struct {
				UUID     string
				Inbounds []string
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.UUID != ref.UUID {
				t.Error("wrong patch")
			}
			if !ignored {
				ids = req.Inbounds
				patched++
			}
			body = ref
		default:
			t.Error("unexpected request", r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{"response": body})
	}))
	defer mock.Close()
	rw := &remnawaveClient{base: mock.URL, http: mock.Client()}
	refs := []remnaSquadRef{ref}
	inspect := func(flow string) (transitAccess, error) {
		return inspectProjectTransit(ctx, rw, db, "project", "c", flow, refs)
	}
	if _, err := inspect(first); err == nil {
		t.Fatal("took over unregistered System")
	}
	refs = nil
	apply := func(flow string, inputs ...string) string {
		t.Helper()
		a, e := inspect(flow)
		if e != nil {
			t.Fatal(e)
		}
		if e = a.provision(ctx, rw); e != nil {
			t.Fatal(e)
		}
		refs = []remnaSquadRef{ref}
		a.selected = map[string]transitBinding{}
		for _, id := range inputs {
			a.selected[id] = transitBinding{tag: "exit-test-direct", inbound: id, profile: "managed"}
		}
		if e = a.attach(ctx, rw, nil); e != nil {
			t.Fatal(e)
		}
		if e = a.syncSystem(ctx, rw, a.system.required, true); e != nil {
			t.Fatal(e)
		}
		return a.vless
	}
	id1 := apply(first, in1, in2)
	id2 := apply(second, in2)
	if id2 == id1 || apply(first, in1, in2) != id1 {
		t.Fatal("identities crossed or rotated")
	}
	apply(first, in1)
	lock.Lock()
	if created != 1 || patched != 1 || len(users) != 2 || !slices.Equal(ids, []string{in1, in2}) {
		t.Error("non-idempotent or lost shared access", created, patched, ids)
	}
	lock.Unlock()
	apply(second, in1)
	lock.Lock()
	if !slices.Equal(ids, []string{in1}) {
		t.Error("stale grant", ids)
	}
	lock.Unlock()
	for _, option := range []*bool{&foreign, &badID, &extra} {
		lock.Lock()
		*option = true
		lock.Unlock()
		if _, e := inspect(first); e == nil {
			t.Fatal("accepted foreign user, identity or client inbound")
		}
		lock.Lock()
		*option = false
		lock.Unlock()
	}
	a, e := inspect(first)
	if e != nil {
		t.Fatal(e)
	}
	if e = a.syncSystem(ctx, rw, []string{in2}, false); e != nil {
		t.Fatal(e)
	}
	apply(second, in1)
	lock.Lock()
	if !slices.Equal(ids, []string{in1, in2}) {
		t.Error("removed staged grant")
	}
	lock.Unlock()
	apply(first, in1)
	a, e = inspect(first)
	if e != nil {
		t.Fatal(e)
	}
	lock.Lock()
	if !slices.Equal(ids, []string{in1}) {
		t.Error("failed to reconcile interrupted apply")
	}
	ignored = true
	lock.Unlock()
	if e = a.syncSystem(ctx, rw, []string{in2}, false); e == nil {
		t.Fatal("ignored patch")
	}
	if _, err := inspectProjectTransit(ctx, rw, db, "other", "c", first, refs); err == nil {
		t.Fatal("foreign project")
	}
	if !flowconfig.ReservedSquad("System") || !flowconfig.ReservedSquad("AXOTTLE-HEALTH") || !flowconfig.ReservedSquad(serviceName(first)) || flowconfig.ReservedSquad("MSK") {
		t.Fatal("client squad filter")
	}
	w := httptest.NewRecorder()
	flowstore.Serve(w, fixtureRequest("GET", "connection-units/"+first+"/configurator", ""), db, "project", first, false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), serviceName(first)) || strings.Contains(w.Body.String(), id1) || strings.Contains(w.Body.String(), id2) {
		t.Fatal("service status", w.Code)
	}
	fixtureSQL(t, db, `DELETE FROM connection_bundles WHERE id='22222222-flow'`)
	lock.Lock()
	ignored = false
	lock.Unlock()
	a, e = inspect(first)
	if e != nil {
		t.Fatal(e)
	}
	if e = a.syncSystem(ctx, rw, []string{in1, in2}, false); e == nil || !strings.Contains(e.Error(), "без Flow") {
		t.Fatal("expanded a detached account's access", e)
	}
}
