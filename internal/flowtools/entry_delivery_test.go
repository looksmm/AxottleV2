package flowtools

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

func TestExplicitEntryPortPreflight(t *testing.T) {
	n := nodeMeta{ID: "a", Name: "Entry", Domain: "a.example"}
	ports := draftGraphPorts(`{"blocks":[{"id":"other","data":{"advanced":{"port":"2053"}}},{"id":"main","data":{"advanced":{"port":443}}}]}`)
	if ports["main"] != 443 || ports["other"] != 2053 {
		t.Fatal(ports)
	}
	desired := intendedEntryPort(map[string]any{"port": 8443}, ports["main"])
	inspect := map[int]portInspectState{443: {OccupiedByOther: true}, 2053: {OccupiedByOther: true}, 8443: {Free: true}, 80: {OccupiedByOther: true}}
	p, _ := resolveSafeEntryPort(desired, nil, n, inspect)
	conflict := requestedPortConflict(desired, p, "TCP", n, "main")
	if p != 8443 || conflict["code"] != "flow.entry_port_conflict" || conflict["port"] != 443 || conflict["field"] != "advanced.port" {
		t.Fatal("explicit 443 must not become 8443", p, conflict)
	}
	if requestedPortConflict(0, p, "TCP", n, "main") != nil {
		t.Fatal("old automatic plans still support fallback")
	}
	inspect[443] = portInspectState{Free: true}
	inspect[8443] = portInspectState{OccupiedByOther: true}
	p, _ = resolveSafeEntryPort(desired, nil, n, inspect)
	if p != 443 || requestedPortConflict(desired, p, "TCP", n, "main") != nil {
		t.Fatal("site on ports 80 and 8443 is not a 443 conflict")
	}
}

func TestEntryEndpointPlan(t *testing.T) {
	n := nodeMeta{ID: "a", Name: "Entry", Domain: "a.example"}
	data := map[string]any{"transport": "xhttp", "security": "reality", "reality": map[string]any{"dest": "a.example:8443", "serverNames": []any{"a.example"}}}
	in, _ := buildEntryInbound("e", data, n, "")
	plan := compiledPlanDoc{Profiles: []compiledProfile{{Role: "entry", NodeIDs: []string{"a"}, InboundNodeIDs: map[string][]string{"e": {"a"}}, InboundBlockIDs: map[string]string{"e": "entry"}, Body: map[string]any{"inbounds": []any{in}}}}}
	get := func() entryEndpoint {
		rows := plannedEntries(&plan, map[string]nodeMeta{"a": n})
		if len(rows) != 1 {
			t.Fatal(rows)
		}
		b, _ := json.Marshal(rows)
		if strings.Contains(string(b), "privateKey") || strings.Contains(string(b), "secret") {
			t.Fatal("listener material exposed")
		}
		return rows[0]
	}
	if row := get(); row.ClientPort != 443 || row.XrayPort != 443 || row.Target != "a.example:8443" || row.Host != "" || row.SNI != "a.example" {
		t.Fatal(row)
	}
	plan.FirstEntries = map[string]firstEntry{"a": {}}
	if row := get(); row.Target != localSiteTarget {
		t.Fatal(row)
	}
	plan.FirstEntries = nil
	n.localSite = true
	for _, port := range []int{443, 9443} {
		in["port"] = port
		if row := get(); row.Target != localSiteTarget || row.SNI != n.Domain || row.ClientPort != port {
			t.Errorf("repeat plan on %d: %+v", port, row)
		}
		if realityTargetOf(in) != "a.example:8443" {
			t.Fatal("preview edited the compiled listener")
		}
	}
	n.localSite = false
	in["port"] = 443
	plan.Palette.Fronts = map[string][]frontDoor{"a": {{Address: "public.example", Port: 9443}}}
	if row := get(); row.ClientPort != 9443 || row.XrayPort != 443 || row.ClientAddress != "public.example" || row.SNI != "a.example" {
		t.Fatal(row)
	}
	plan.Palette.Fronts = nil
	plan.Palette.Yandex = map[string]flowconfig.YandexOrigin{"a": {Address: "cdn.example"}}
	in["port"] = 9003
	if row := get(); row.ClientPort != 443 || row.XrayPort != 9003 || row.ClientAddress != "cdn.example" || row.Host != "cdn.example" {
		t.Fatal(row)
	}
	manual, _ := buildEntryInbound("e", map[string]any{"transport": "xhttp", "transport_settings": map[string]any{"host": "transport.example"}, "reality": map[string]any{"serverNames": []any{"sni.example"}, "dest": "sni.example:9443"}}, n, "")
	row := entryEndpointFor(manual, n, "entry")
	if row.Host != "transport.example" || row.SNI != "sni.example" || row.ClientAddress != "a.example" || row.Target != "sni.example:9443" {
		t.Fatal(row)
	}
}

func TestEntryHTTPPathByNetwork(t *testing.T) {
	for _, tc := range []struct{ network, key, path, want string }{
		{"raw", "xhttpSettings", "/stale", ""},
		{"tcp", "splithttpSettings", "/stale", ""},
		{"grpc", "grpcSettings", "/ignored", ""},
		{"hysteria", "hysteriaSettings", "", ""},
		{"unknown", "xhttpSettings", "/", ""},
		{"ws", "wsSettings", "/ws", "/ws"},
		{"ws", "wsSettings", "", "/"},
		{"httpupgrade", "httpupgradeSettings", "/up", "/up"},
		{"httpupgrade", "httpupgradeSettings", "", "/"},
		{"xhttp", "xhttpSettings", "", "/"},
		{"xhttp", "splithttpSettings", "/old", "/old"},
		{"splithttp", "xhttpSettings", "/x", "/x"},
		{"splithttp", "splithttpSettings", "/split", "/split"},
	} {
		ss := map[string]any{"network": tc.network, tc.key: map[string]any{"path": tc.path}}
		in := map[string]any{"streamSettings": ss}
		profile := &compiledProfile{Body: map[string]any{"inbounds": []any{in}}}
		if got, client := entryPath(in), extractEntryClientTransport(profile).Path; got != tc.want || client != tc.want {
			t.Errorf("%s: entry=%q client=%q, want %q", tc.network, got, client, tc.want)
		}
	}
}

type deliveryFixture func(*http.Request) (*http.Response, error)

func (fn deliveryFixture) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestManagedDeliverySwitchTransport(t *testing.T) {
	for _, tc := range []struct{ name, old, explicit, want, alpn string }{
		{"ws", "old.example", "", "", "http/1.1"},
		{"tls", "old.example", "", "", "h2"},
		{"manual", "manual.example", "", "manual.example", "h2"},
		{"configured", "old.example", "chosen.example", "chosen.example", "h2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hosts []remnaHostSummary
			for _, id := range []string{"public", "hidden"} {
				hosts = append(hosts, remnaHostSummary{UUID: id, Host: tc.old, SNI: "old.example", Address: "old.example", ALPN: json.RawMessage(`"` + tc.alpn + `"`), IsHidden: id == "hidden"})
			}
			patches, reads := 0, 0
			client := &remnawaveClient{base: "https://fixture.test", http: &http.Client{Transport: deliveryFixture(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/api/hosts" {
					t.Fatal("unexpected resource", r.URL.Path)
				}
				var response any
				switch r.Method {
				case http.MethodGet:
					reads++
					response = hosts
				case http.MethodPatch:
					patches++
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
					if tc.old == "manual.example" {
						if _, ok := body["host"]; ok {
							t.Fatal("overwrote operator's transport Host")
						}
					} else if v, ok := body["host"]; (!ok && patches <= 2) || stringVal(v) != tc.want || (tc.want == "" && v != nil) {
						t.Fatalf("incorrect host PATCH, value=%v, present=%v", v, ok)
					}
					for i, h := range hosts {
						if h.UUID != body["uuid"] {
							continue
						}
						replacement := remnaHostSummary{}
						if _, ok := body["host"]; !ok {
							replacement.Host = h.Host
						}
						b, _ := json.Marshal(body)
						if err := json.Unmarshal(b, &replacement); err != nil {
							t.Fatal(err)
						}
						hosts[i] = replacement
					}
					response = map[string]any{"uuid": body["uuid"]}
				default:
					t.Fatal("retry must not create another host", r.Method)
				}
				b, _ := json.Marshal(map[string]any{"response": response})
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b))}, nil
			})}}
			for range 2 {
				client.delivery = newHostDelivery(hosts)
				client.delivery.transportHost["in"] = tc.explicit
				for _, h := range hosts {
					p := hostUpsertParams{IsHidden: h.IsHidden, Remark: h.UUID, ProfileUUID: "profile", InboundUUID: "in", Address: "current.example", SNI: "sni.example", Port: 443, Path: "/x"}
					if !h.IsHidden {
						p.XrayJSONTemplateUUID = "template"
					}
					if _, err := client.writeHost(t.Context(), h.UUID, p); err != nil {
						t.Fatal(err)
					}
				}
				if err := client.verifyDelivery(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			for _, mutate := range []func(*remnaHostSummary){
				func(h *remnaHostSummary) { h.UUID = "other" },
				func(h *remnaHostSummary) { h.Inbound.ProfileUUID = "other" },
				func(h *remnaHostSummary) { h.Inbound.InboundUUID = "other" },
				func(h *remnaHostSummary) { h.Address = "other.example" },
				func(h *remnaHostSummary) { h.Port = 8443 },
				func(h *remnaHostSummary) { h.SNI = "other.example" },
				func(h *remnaHostSummary) { h.Host = "other.example" },
				func(h *remnaHostSummary) { h.TemplateUUID = "other" },
			} {
				bad := append([]remnaHostSummary(nil), hosts...)
				mutate(&bad[0])
				if client.delivery.verify(bad) == nil {
					t.Fatal("unconfirmed write reported success")
				}
			}
			if client.delivery.verify(hosts[:1]) == nil || client.delivery.verify(append(hosts, hosts[1])) == nil {
				t.Fatal("missing or duplicate hidden host")
			}
			hosts[1].Host = "old.example"
			if client.verifyDelivery(t.Context()) == nil || patches != 4 || reads != 3 {
				t.Fatal("readback must fail without retries", reads, patches)
			}
		})
	}
}

func TestHostHTTPOverridesFollowInbound(t *testing.T) {
	for _, network := range []string{"tcp", "raw", "grpc", "xhttp", "splithttp", "httpupgrade"} {
		t.Run(network, func(t *testing.T) {
			xhttp := network == "xhttp" || network == "splithttp"
			httpPath := xhttp || network == "httpupgrade"
			var body map[string]any
			rw := remnawaveClient{base: "https://fixture.test", transport: flowconfig.XHTTP{Managed: true, Padding: "100-800"},
				http: &http.Client{Transport: deliveryFixture(func(r *http.Request) (*http.Response, error) {
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
					if r.URL.Path != "/api/hosts" || (r.Method == "POST") != (body["uuid"] == nil) {
						t.Fatal(r.Method, r.URL.Path)
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"response":{"uuid":"host"}}`))}, nil
				})}}
			for _, hidden := range []bool{false, true} {
				// Even an obsolete path in the input cannot opt TCP or gRPC into XHTTP.
				p := hostUpsertParams{ProfileUUID: "profile", InboundUUID: "in", Network: network, Path: "/old", Port: 9443, IsHidden: hidden}
				if hidden {
					r := injectRelayTarget{ProfileUUID: p.ProfileUUID, InboundUUID: p.InboundUUID, Network: network, Path: p.Path, Port: p.Port}
					p = r.hostParams("chrome", 61001)
					p.IsHidden = true
				}
				for _, old := range []bool{false, true} {
					id := ""
					var before []remnaHostSummary
					if old {
						id = "host"
						before = []remnaHostSummary{{UUID: id, Path: "/", Extra: map[string]any{"xPaddingBytes": "500"}}}
					}
					body = nil
					rw.delivery = newHostDelivery(before)
					if _, err := rw.writeHost(t.Context(), id, p); err != nil {
						t.Fatal(err)
					}
					path, hasPath := body["path"]
					extra, hasExtra := body["xhttpExtraParams"]
					if hasPath != (httpPath || old) || hasExtra != (xhttp || old) {
						t.Fatalf("wrong fields on old=%t hidden=%t: %v", old, hidden, body)
					}
					if (httpPath && path != p.Path) || (!httpPath && path != nil) || (xhttp && cloneMap(extra)["xPaddingBytes"] != "100-800") || (!xhttp && extra != nil) {
						t.Fatalf("wrong overrides on old=%t hidden=%t: %v", old, hidden, body)
					}
					var saved remnaHostSummary
					raw, _ := json.Marshal(body)
					if err := json.Unmarshal(raw, &saved); err != nil {
						t.Fatal(err)
					}
					saved.UUID = "host"
					if err := rw.delivery.verify([]remnaHostSummary{saved}); err != nil {
						t.Fatal(err)
					}
					if !httpPath {
						saved.Path = "/"
						if rw.delivery.verify([]remnaHostSummary{saved}) == nil {
							t.Fatal("stale path accepted")
						}
						saved.Path, saved.Extra = "", map[string]any{"xmux": true}
						if rw.delivery.verify([]remnaHostSummary{saved}) == nil {
							t.Fatal("stale XHTTP options accepted")
						}
					}
				}
			}
		})
	}
}
