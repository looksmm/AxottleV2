package flowtools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProtectManualProfile(t *testing.T) {
	var n remnaNode
	n.UUID = "n"
	n.ConfigProfile.ActiveConfigProfileUUID = "manual"
	c := &remnawaveClient{}
	if _, err := c.inspectProfile(t.Context(), "node", n, false); err == nil {
		t.Fatal("missing active list")
	}
	n.ConfigProfile.ActiveInbounds = []remnaInboundRef{{"a", "manual"}}
	if _, err := c.inspectProfile(t.Context(), "node", n, false); err == nil {
		t.Fatal("unowned profile allowed")
	}
	n.ConfigProfile.ActiveInbounds = []remnaInboundRef{}
	if g, err := c.inspectProfile(t.Context(), "node", n, false); err != nil || g.live.UUID != "" {
		t.Fatal("empty standby", err)
	}
}

func TestProfileAssignmentFailure(t *testing.T) {
	for _, mode := range []string{"drift", "remove", "rejected", "lost-response", "concurrent"} {
		t.Run(mode, func(t *testing.T) {
			var node remnaNode
			node.UUID = "n"
			node.ConfigProfile.ActiveConfigProfileUUID = "p"
			node.ConfigProfile.ActiveInbounds = []remnaInboundRef{{"a", "active"}}
			old := map[string]any{"inbounds": []any{map[string]any{"tag": "active"}, map[string]any{"tag": "off"}}}
			next := cloneMap(old)
			next["inbounds"] = append(sliceAny(next["inbounds"]), map[string]any{"tag": "fresh", "port": 2053})
			prof := remnaConfigProfile{UUID: "p", Name: "axottle-entry-test", Config: old, Inbounds: []remnaInboundRef{{"a", "active"}, {"o", "off"}}}
			writes := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reply := func(body any) { json.NewEncoder(w).Encode(map[string]any{"response": body}) }
				switch r.Method + " " + r.URL.Path {
				case "GET /api/nodes/n":
					reply(node)
				case "GET /api/config-profiles/p":
					reply(prof)
				case "PATCH /api/config-profiles":
					writes++
					var q remnaConfigProfile
					if json.NewDecoder(r.Body).Decode(&q) != nil || q.UUID != "p" {
						t.Error("wrong patch")
					}
					prof.Config = q.Config
					prof.Inbounds = prof.Inbounds[:2]
					if profileContainsInboundTag(q.Config, "fresh") {
						prof.Inbounds = append(prof.Inbounds, remnaInboundRef{"b", "fresh"})
					}
					reply(prof)
				case "PATCH /api/nodes":
					var q struct {
						ConfigProfile struct{ ActiveInbounds []string }
					}
					if json.NewDecoder(r.Body).Decode(&q) != nil || fmt.Sprint(q.ConfigProfile.ActiveInbounds) != "[a b]" {
						t.Error("unexpected active set")
					}
					if mode == "lost-response" {
						node.ConfigProfile.ActiveInbounds = append(node.ConfigProfile.ActiveInbounds, remnaInboundRef{"b", "fresh"})
					}
					if mode == "concurrent" {
						prof.Config["operator"] = "change"
					}
					w.WriteHeader(502)
				default:
					t.Error(r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			c := &remnawaveClient{base: server.URL, http: server.Client()}
			g, err := c.inspectProfile(t.Context(), "node", node, true)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "remove" {
				next["inbounds"] = []any{}
			}
			if mode == "drift" {
				node.ConfigProfile.ActiveConfigProfileUUID = "other"
			}
			_, err = c.saveBoundProfile(t.Context(), g, prof.Name, next)
			if (err == nil) != (mode == "lost-response") {
				t.Fatal("unexpected result", err)
			}
			switch mode {
			case "drift", "remove":
				if writes != 0 {
					t.Error("unexpected write")
				}
			case "rejected":
				if writes != 2 || profileContainsInboundTag(prof.Config, "fresh") {
					t.Error("missing compensation")
				}
			case "lost-response":
				if writes != 1 || !profileContainsInboundTag(prof.Config, "fresh") {
					t.Error("reverted successful write")
				}
			case "concurrent":
				if writes != 1 || prof.Config["operator"] != "change" {
					t.Error("clobbered concurrent edit")
				}
			}
		})
	}
}
