package flowtools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2/internal/geoassets"
)

func TestApplyPreservesCustomClientRules(t *testing.T) {
	const flow = "12345678-9"
	for _, mode := range []string{ConfiguratorModeServerBalancer, ConfiguratorModeInjectHosts, ConfiguratorModeInjectHostsRelays} {
		t.Run(mode, func(t *testing.T) {
			topo := injectTopology{
				PrimaryExits: []injectExitTarget{{NodeName: "exit", Network: "tcp", ProfileUUID: "p", InboundUUID: "in"}},
				Relays:       []injectRelayTarget{{NodeName: "relay", Network: "tcp", ProfileUUID: "q", InboundUUID: "other"}},
			}
			p := geoassets.Policy{Tag: "202612121847", Layered: true, Default: true, Strategy: "IPIfNonMatch", DirectDNS: "yandex", ProxyDNS: "cloudflare", FallbackDNS: "google", Domains: []string{"domain:updated.org", "geosite:category-ru"}, IPs: []string{"geoip:ru"}}
			manual := []any{
				map[string]any{"type": "field", "inboundTag": []any{"socks"}, "port": "25", "outboundTag": "direct"},
				map[string]any{"type": "field", "domain": []any{"domain:keep.example"}, "outboundTag": "direct", "ruleTag": "ops"},
			}
			build := func(p *geoassets.Policy) map[string]any {
				if mode == ConfiguratorModeServerBalancer {
					return buildServerTemplate(p, manual...)
				}
				return buildInjectTemplate(flow, mode, topo, bundleBalancerSettings{}, p, manual...)
			}
			old := p
			old.Domains = []string{"domain:old.example"}
			live := build(&old)
			routing := live["routing"].(map[string]any)
			routing["rules"] = slices.Insert(routing["rules"].([]any), 0, any(map[string]any{"type": "field", "ruleTag": "AXO-CLIENT-AI", "domain": []any{"domain:retired.example"}, "balancerTag": "axo-ai"}))
			var mu sync.Mutex
			var changed bool
			var writes, reads int
			name := clientTemplateName(flow, mode)
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				var v any
				switch r.Method + " " + r.URL.Path {
				case "GET /api/subscription-templates":
					v = map[string]any{"templates": []any{map[string]any{"name": name, "uuid": "stable", "templateType": "XRAY_JSON"}}}
				case "GET /api/subscription-templates/stable":
					reads++
					if changed && reads%2 == 0 {
						live["changed"] = true
					}
					v = map[string]any{"uuid": "stable", "name": name, "templateType": "XRAY_JSON", "templateJson": live}
				case "PATCH /api/subscription-templates":
					var patch struct {
						UUID         string
						TemplateJSON map[string]any
					}
					if json.NewDecoder(r.Body).Decode(&patch) != nil || patch.UUID != "stable" {
						t.Error("wrong UUID")
					}
					live = patch.TemplateJSON
					writes++
				case "POST /api/hosts":
					v = map[string]any{"uuid": "hidden"}
				default:
					t.Error(r.Method, r.URL.Path)
					w.WriteHeader(400)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"response": v})
			}))
			defer mock.Close()
			rw := remnawaveClient{base: mock.URL, http: mock.Client()}
			apply := func(policy *geoassets.Policy) error {
				id, _, err := reconcileConfiguratorClientDelivery(t.Context(), &rw, nil, flow, mode, bundleMeta{GeoDirect: policy}, nil, topo, clientTransportSpec{Network: "tcp"})
				if err == nil && id != "stable" {
					t.Fatal("template replaced")
				}
				return err
			}
			off := p
			off.RoutesOff = true
			for _, policy := range []*geoassets.Policy{&p, &p, &off, &off, nil, nil, &p} {
				if err := apply(policy); err != nil {
					t.Fatal(err)
				}
				want, _ := json.Marshal(build(policy))
				mu.Lock()
				got, _ := json.Marshal(live)
				mu.Unlock()
				if string(got) != string(want) || strings.Count(string(got), "domain:keep.example") != 1 {
					t.Fatalf("rules changed or stale selector carried over: %s", got)
				}
			}
			mu.Lock()
			changed = true
			before := writes
			mu.Unlock()
			if err := apply(&p); err == nil {
				t.Fatal("overwrote concurrent edit")
			}
			mu.Lock()
			defer mu.Unlock()
			if writes != before {
				t.Fatal("unexpected PATCH")
			}
		})
	}
}

func TestClientRoutingRefusesUnknownTemplateOrMissingDestination(t *testing.T) {
	if _, err := geoassets.CustomFlowRules(map[string]any{}, true, "FLOW"); err == nil {
		t.Fatal("accepted incomplete template")
	}
	rule := map[string]any{"type": "field", "balancerTag": "retired", "domain": []any{"example.org"}}
	doc := buildServerBalancerTemplate()
	before := cloneMap(doc)
	if err := checkCustomDestinations(doc, []any{rule}, false); err == nil || !reflect.DeepEqual(cloneMap(doc), before) {
		t.Fatal("dangling destination")
	}
}

func TestClientRoutingRefusesAmbiguousCatalogAndUntrustedDocument(t *testing.T) {
	const flow = "12345678-9"
	name := clientTemplateName(flow, ConfiguratorModeServerBalancer)
	item := map[string]any{"name": name, "uuid": "stable", "templateType": "XRAY_JSON"}
	for _, reason := range []string{"unknown", "truncated", "duplicate", "different name", "different UUID", "different type", "malformed"} {
		t.Run(reason, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("unexpected write")
					w.WriteHeader(400)
					return
				}
				v := map[string]any{"templates": []any{item}}
				switch r.URL.Path {
				case "/api/subscription-templates":
					switch reason {
					case "unknown":
						delete(v, "templates")
					case "truncated":
						v["total"] = 2
					case "duplicate":
						v["templates"] = []any{item, item}
					}
				case "/api/subscription-templates/stable":
					v = map[string]any{"name": name, "uuid": "stable", "templateType": "XRAY_JSON", "templateJson": buildServerBalancerTemplate()}
					switch reason {
					case "different name":
						v["name"] = "another"
					case "different UUID":
						v["uuid"] = "another"
					case "different type":
						v["templateType"] = "other"
					case "malformed":
						v["templateJson"] = map[string]any{}
					default:
						t.Error("ambiguous lookup")
					}
				default:
					t.Error(r.URL.Path)
				}
				json.NewEncoder(w).Encode(map[string]any{"response": v})
			}))
			defer srv.Close()
			rw := remnawaveClient{base: srv.URL, http: srv.Client()}
			if _, _, err := reconcileConfiguratorClientDelivery(t.Context(), &rw, nil, flow, ConfiguratorModeServerBalancer, bundleMeta{}, nil, injectTopology{}, clientTransportSpec{}); err == nil {
				t.Fatal("untrusted template accepted")
			}
		})
	}
}

func TestManagedXHTTPClientPreset(t *testing.T) {
	sent := make(chan remnaHostSummary, 1)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var h remnaHostSummary
		if err := json.NewDecoder(r.Body).Decode(&h); err != nil {
			t.Error(err)
		}
		sent <- h
		json.NewEncoder(w).Encode(map[string]any{"response": map[string]string{"uuid": "test"}})
	}))
	defer mock.Close()
	base := flowconfig.XHTTP{Managed: true, Mode: "stream-one", Padding: "100-1000", Connections: "2-6", Reuse: "300-600", Requests: "1000-2000", KeepAlive: 600, Lifetime: "1200-2400"}
	rw := remnawaveClient{base: mock.URL, http: mock.Client(), transport: base, extras: map[string]map[string]any{"test": {"other": true}}}
	for _, tc := range []struct {
		inbound  string
		keep     int
		secs     string
		wantKeep int
		wantSecs string
	}{{"global", 600, "1200-2400", 30, "180-300"}, {"override", 600, "1200-2400", 30, "180-300"}, {"override", 45, "1200-2400", 45, "1200-2400"}, {"override", 600, "900", 600, "900"}} {
		x := base
		x.KeepAlive, x.Lifetime = tc.keep, tc.secs
		rw.inboundXHTTP = map[string]flowconfig.XHTTP{"override": x}
		_, err := rw.writeHost(t.Context(), "test", hostUpsertParams{IsHidden: true, InboundUUID: tc.inbound, Network: "xhttp", Address: "example.org", Port: 443})
		if err != nil {
			t.Fatal(err)
		}
		extra := (<-sent).Extra
		mux, _ := extra["xmux"].(map[string]any)
		if intVal(mux["hKeepAlivePeriod"]) != tc.wantKeep || mux["hMaxReusableSecs"] != tc.wantSecs || mux["maxConnections"] != "2-6" || extra["other"] != true || rw.transport != base || rw.inboundXHTTP["override"] != x {
			t.Fatal(extra)
		}
	}
}
