package flowtools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
)

func TestUDPActivation(t *testing.T) {
	for _, tc := range []struct {
		name             string
		ready            int
		unknown, foreign bool
		calls            int
		success          bool
	}{
		{"already running", 1, false, false, 0, true},
		{"normal startup", 4, false, false, 0, true},
		{"second binding skipped", 6, false, false, 1, true},
		{"never started", 0, false, false, 1, false},
		{"owner changed", 0, false, true, 0, false},
		{"inventory failed", 0, true, false, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				count, reloads := 0, 0
				e := waitForUDP(t.Context(), 443, func() (portInspectState, bool) {
					count++
					if count == tc.ready {
						return portInspectState{OwnedByXray: true}, true
					}
					if count == 4 && tc.unknown {
						return portInspectState{}, false
					}
					if count == 4 && tc.foreign {
						return portInspectState{OccupiedByOther: true}, true
					}
					return portInspectState{Free: true}, true
				}, func() error { reloads++; return nil })
				if (e == nil) != tc.success || reloads != tc.calls {
					t.Fatalf("calls=%d, err=%v", reloads, e)
				}
			})
		})
	}
}

func TestReloadForUDPChecksLiveBinding(t *testing.T) {
	var n remnaNode
	n.UUID = "one"
	n.ConfigProfile.ActiveConfigProfileUUID = "profile"
	n.ConfigProfile.ActiveInbounds = []remnaInboundRef{{"tcp", "entry"}, {"udp", "hy"}}
	p := remnaConfigProfile{UUID: "profile", Config: map[string]any{"saved": true}, Inbounds: n.ConfigProfile.ActiveInbounds}
	after := profileGuard{node: n, live: p}
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"response": v}) }
		switch r.Method + " " + r.URL.Path {
		case "GET /api/config-profiles/profile":
			reply(p)
		case "GET /api/nodes/one":
			reply(n)
		case "POST /api/nodes/one/actions/restart":
			var data map[string]bool
			if json.NewDecoder(r.Body).Decode(&data) != nil || !data["forceRestart"] {
				t.Error("wrong restart action")
			}
			posts++
			reply(true)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	rw := remnawaveClient{base: srv.URL, http: srv.Client()}
	if e := rw.reloadBoundListener(t.Context(), after, "hy"); e != nil {
		t.Fatal(e)
	}
	p.Config = map[string]any{"changed": true}
	if rw.reloadBoundListener(t.Context(), after, "hy") == nil {
		t.Error("accepted a changed profile")
	}
	p.Config = after.live.Config
	n.ConfigProfile.ActiveInbounds = n.ConfigProfile.ActiveInbounds[:1]
	if rw.reloadBoundListener(t.Context(), after, "hy") == nil || posts != 1 {
		t.Error("restarted after drift")
	}
}
