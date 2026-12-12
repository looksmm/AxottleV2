package flowtools

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestXHTTPPingPlanAndExit(t *testing.T) {
	var firstRevision string
	for _, disabled := range []bool{false, true} {
		input := balancedPoolInput()
		input.Configurator.Mode = ConfiguratorModeInjectHosts
		input.Configurator.DisableXHTTPPing = disabled
		doc, supported, err := buildDirectCompilePlan(input)
		if err != nil || !supported {
			t.Fatal(err)
		}
		revision := stringVal(doc["revision"])
		if revision == "" || revision == firstRevision {
			t.Fatal("plan must track settings")
		}
		firstRevision = revision
		raw, _ := json.Marshal(doc)
		var plan compiledPlanDoc
		if err := json.Unmarshal(raw, &plan); err != nil {
			t.Fatal(err)
		}
		spec := extractEntryClientTransport(&plan.Profiles[0])
		if spec.SettingsValue["h2Params"] != nil {
			t.Fatal("server settings copied into client")
		}
		spec.DisableXHTTPPing = disabled
		var previous map[string]any
		for i := 0; i < 2; i++ {
			exit, _, _, _, err := buildPerExitNodeConfig("node-ne1", input.Nodes["node-ne1"], &plan.Profiles[1], previous, nil, "11111111-2222-4333-8444-555555555555", true, spec)
			if err != nil {
				t.Fatal(err)
			}
			previous = exit
			for _, cfg := range []map[string]any{plan.Profiles[0].Body, exit} {
				b, _ := json.Marshal(cfg["outbounds"])
				if bytes.Contains(b, []byte("h2Params")) {
					t.Fatal("injected in outbound")
				}
				found := 0
				for _, v := range sliceAny(cfg["inbounds"]) {
					s := v.(map[string]any)["streamSettings"].(map[string]any)
					b, _ := json.Marshal(s)
					xhttp := s["network"] == "xhttp"
					if xhttp {
						found++
					}
					if bytes.Contains(b, []byte(`"SendPingTimeout":60000000000`)) != (xhttp && !disabled) || bytes.Contains(b, []byte(`"PingTimeout":30000000000`)) != (xhttp && !disabled) {
						t.Fatalf("bad settings for %v disabled=%v", s["network"], disabled)
					}
				}
				if found == 0 {
					t.Fatal("no XHTTP coverage")
				}
			}
		}
	}
}

func TestPingSharedEntryKeepsLiveMode(t *testing.T) {
	live := map[string]any{"tag": "entry-old", "listen": "0.0.0.0", "port": 443, "protocol": "vless", "streamSettings": map[string]any{"network": "xhttp", "security": "reality", "xhttpSettings": map[string]any{"path": "/live", "mode": "packet-up"}, "realitySettings": map[string]any{"target": "front.example:8443", "privateKey": "sample"}}}
	existing := map[string]any{"inbounds": []any{live}}
	frag := map[string]any{"inbounds": []any{map[string]any{"tag": "entry-new", "port": 443, "streamSettings": map[string]any{"network": "xhttp", "xhttpSettings": map[string]any{"mode": "auto"}}}}}
	for _, disabled := range []bool{false, true} {
		merged, tag, err := mergeEntryWithPing(existing, frag, "front.example", "entry-new", 443, "61002", disabled)
		if err != nil || tag != "entry-old" {
			t.Fatal(tag, err)
		}
		ss := sliceAny(merged["inbounds"])[0].(map[string]any)["streamSettings"].(map[string]any)
		x := ss["xhttpSettings"].(map[string]any)
		if x["mode"] != "packet-up" || x["path"] != "/live" || (x["h2Params"] == nil) != disabled || ss["realitySettings"].(map[string]any)["privateKey"] != "sample" {
			t.Fatal("shared listener lost live settings")
		}
		existing = merged
	}
}

func TestPingRespectsOtherExitListenersAndLiveLimits(t *testing.T) {
	input := balancedPoolInput()
	input.Configurator.Mode = ConfiguratorModeInjectHosts
	doc, supported, err := buildDirectCompilePlan(input)
	if err != nil || !supported {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(doc)
	var plan compiledPlanDoc
	if err := json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	spec := extractEntryClientTransport(&plan.Profiles[0])
	transit := &plan.Profiles[1]
	build := func(existing map[string]any) map[string]any {
		t.Helper()
		cfg, _, _, _, err := buildPerExitNodeConfig("node-ne1", input.Nodes["node-ne1"], transit, existing, nil, "11111111-2222-4333-8444-555555555555", true, spec)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	params := func(cfg map[string]any) map[string]any {
		t.Helper()
		for _, v := range sliceAny(cfg["inbounds"]) {
			s := v.(map[string]any)["streamSettings"].(map[string]any)
			if s["network"] == "xhttp" {
				return s["xhttpSettings"].(map[string]any)["h2Params"].(map[string]any)
			}
		}
		t.Fatal("missing XHTTP listener")
		return nil
	}
	current := build(nil)
	params(current)["MaxConcurrentStreams"] = 300
	spec.DisableXHTTPPing = true
	disabled := build(current)
	if h := params(disabled); len(h) != 1 || intVal(h["MaxConcurrentStreams"]) != 300 {
		t.Fatal("unexpected settings after opt-out", h)
	}
	transit.InboundNodeIDs = nil // apply a different Flow with no matching inbound
	spec.DisableXHTTPPing = false
	if h := params(build(disabled)); len(h) != 1 || intVal(h["MaxConcurrentStreams"]) != 300 {
		t.Fatal("another listener was changed", h)
	}
}
