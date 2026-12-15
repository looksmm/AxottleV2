package flowtools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
)

func TestHealthEntrySync(t *testing.T) {
	const next = "11111111-2222-4333-8444-333333333333"
	for _, tc := range []string{"add", "numeric", "wrong-id", "foreign", "shared", "changed", "ignored"} {
		t.Run(tc, func(t *testing.T) {
			var reads, writes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var reply any
				switch r.Method + " " + r.URL.Path {
				case "GET /api/internal-squads/" + testServiceSquad:
					members := 1
					if tc == "shared" {
						members++
					}
					ids := []remnaInboundRef{{UUID: testPreviousID}}
					if (reads.Add(1) > 1 && tc == "changed") || (writes.Load() > 0 && tc != "ignored") {
						ids = append(ids, remnaInboundRef{UUID: next})
					}
					reply = map[string]any{"uuid": testServiceSquad, "name": "axottle-health", "info": map[string]int{"membersCount": members}, "inbounds": ids}
				case "GET /api/users/by-username/axottle-health-probe":
					user := testServiceID
					if tc == "foreign" {
						user = next
					}
					reply = map[string]any{"id": 12345, "uuid": user, "username": "axottle-health-probe", "shortUuid": "short", "status": "ACTIVE", "expireAt": "2099-01-01T00:00:00Z", "activeInternalSquads": []remnaSquadRef{{UUID: testServiceSquad, Name: "axottle-health"}}}
				case "PATCH /api/internal-squads":
					var req struct {
						UUID     string
						Inbounds []string
					}
					if json.NewDecoder(r.Body).Decode(&req) != nil || req.UUID != testServiceSquad || !slices.Equal(req.Inbounds, []string{testPreviousID, next}) {
						t.Error("wrong grant")
					}
					writes.Add(1)
				default:
					t.Error("unexpected operation")
				}
				json.NewEncoder(w).Encode(map[string]any{"response": reply})
			}))
			defer srv.Close()
			saved := testServiceID
			if tc == "numeric" {
				saved = "12345"
			}
			if tc == "wrong-id" {
				saved = "12346"
			}
			sync := func() error {
				return grantHealthEntries(t.Context(), &remnawaveClient{base: srv.URL, http: srv.Client()}, testServiceSquad, saved, "short", []pushedEntry{{InboundUUID: next}, {InboundUUID: next}})
			}
			if err := sync(); tc == "add" || tc == "numeric" {
				if err != nil || sync() != nil || writes.Load() != 1 {
					t.Fatal("not idempotent", err)
				}
			} else if err == nil || (tc != "ignored" && writes.Load() != 0) {
				t.Fatal("unconfirmed access", tc)
			}
		})
	}
}
