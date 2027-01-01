package flowtools

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/looksmm/AxottleV2/internal/geoassets"
	"github.com/looksmm/AxottleV2/internal/xraytest"
)

func TestXrayTransitAndProxyOutbounds(t *testing.T) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var outs []any
	for _, network := range []string{"raw", "xhttp", "grpc"} {
		cfg := map[string]any{"transport": network, "transport_settings": map[string]any{"path": "/lab", "mode": "auto", "serviceName": "lab"}}
		o, _, _ := buildTransitPair("out-"+network, "in-"+network, cfg, nodeMeta{Domain: "exit.example.org"}, "", "192.0.2.1")
		peer := o["settings"].(map[string]any)
		if peer["address"] != "192.0.2.1" || peer["id"] != "<auto>" || peer["vnext"] != nil || peer["encryption"] != "none" {
			t.Fatal(network)
		}
		peer["id"] = testServiceID
		r := o["streamSettings"].(map[string]any)["realitySettings"].(map[string]any)
		r["shortId"] = "abcd"
		r["password"] = base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes())
		r["publicKey"] = r["password"]
		outs = append(outs, o)
	}
	for _, backend := range []string{"psiphon", "hybrid"} {
		members, _, _ := buildWarpArtifacts("warp-"+backend, "block", "node", map[string]any{"backend": backend})
		found := false
		for _, out := range members {
			if out["protocol"] == "socks" {
				settings := out["settings"].(map[string]any)
				if settings["servers"] != nil || settings["address"] != "127.0.0.1" || settings["port"] != 1080 {
					t.Fatal(backend)
				}
				found = true
			}
			outs = append(outs, out)
		}
		if !found {
			t.Fatal("missing Psiphon")
		}
	}
	ext, err := externalVLESS("vless://" + testServiceID + "@edge.example.org:443?security=tls&type=tcp&flow=xtls-rprx-vision")
	if err != nil {
		t.Fatal(err)
	}
	ext["tag"] = "external"
	outs = append(outs, ext)
	for _, protocol := range []string{"socks", "http"} {
		o, err := new(paletteCompiler).outbound(dcBlock{Type: "external_proxy", ID: protocol, Data: map[string]any{"proxy_type": protocol, "address": "edge.example.org", "port": 8080}}, "test")
		if err != nil {
			t.Fatal(err)
		}
		s := o["settings"].(map[string]any)
		if len(s) != 2 || s["address"] != "edge.example.org" || s["port"] != 8080 {
			t.Fatal("unexpected auth or server list")
		}
		s["user"], s["pass"] = "fixture", "test"
		outs = append(outs, o)
	}
	raw, err := json.Marshal(map[string]any{"outbounds": outs})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("parser", func(t *testing.T) { xraytest.Check(t, raw) })
}

func TestSharedEntryPreservesSeparateRoute(t *testing.T) {
	// A standalone test group and the managed Flow use the same entry tag
	// and some of the very same exits. Only one route belongs to this Apply.
	entry := map[string]any{"protocol": "vless", "tag": "entry", "port": 443, "listen": "0.0.0.0", "streamSettings": map[string]any{
		"network": "raw", "security": "reality", "realitySettings": map[string]any{"target": localSiteTarget, "privateKey": "fixture", "shortIds": []any{"ab", "cd"}}}}
	bal := map[string]any{"tag": "alternate", "selector": []any{"shared-out"}}
	manual := []any{
		map[string]any{"inboundTag": []any{"entry"}, "network": "tcp,udp", "port": "8080", "outboundTag": "shared-out"},
		map[string]any{"inboundTag": []any{"entry", "other"}, "network": "tcp,udp", "outboundTag": "shared-out"},
		map[string]any{"inboundTag": []any{"entry"}, "vlessRoute": "62001", "user": []any{"operator"}, "outboundTag": "shared-out"},
		map[string]any{"inboundTag": []any{"other"}, "vlessRoute": "62001", "network": "tcp,udp", "outboundTag": "shared-out"},
		map[string]any{"ruleTag": "manual", "inboundTag": []any{"entry"}, "network": "tcp,udp", "port": "8080", "outboundTag": "shared-out"},
		map[string]any{"ruleTag": "manual-block", "inboundTag": []any{"entry"}, "vlessRoute": "62001", "domain": []any{"domain:blocked.example.org"}, "outboundTag": "BLOCK"},
		map[string]any{"type": "field", "network": "udp", "port": "25,465,587,2525", "outboundTag": "BLOCK"},
		map[string]any{"vlessRoute": "62002", "outboundTag": "BLOCK", "protocol": []any{"bittorrent"}},
		map[string]any{"vlessRoute": "62002", "inboundTag": []any{"entry"}, "domain": []any{"domain:example.org"}, "outboundTag": "shared-out"},
		map[string]any{"vlessRoute": "62002", "inboundTag": []any{"entry"}, "network": "tcp,udp", "balancerTag": "alternate"},
	}
	live := map[string]any{"inbounds": []any{entry}, "routing": map[string]any{"rules": manual, "balancers": []any{bal}},
		"dns": map[string]any{"servers": []any{"dns.example.org"}}, "log": map[string]any{"loglevel": "error"}}
	frag := map[string]any{"inbounds": []any{entry}, "outbounds": []any{map[string]any{"tag": "shared-out", "protocol": "vless"}},
		"routing": map[string]any{"rules": []any{map[string]any{"type": "field", "network": "tcp,udp", "inboundTag": []any{"entry"}, "outboundTag": "shared-out"}}}}
	before, _ := json.Marshal(live)
	for range 2 {
		merged, _, err := mergeSharedEntryConfig(live, frag, "example.org", "entry", 443, "62001")
		if err != nil {
			t.Fatal(err)
		}
		rt := merged["routing"].(map[string]any)
		if !reflect.DeepEqual(rt["balancers"], []any{bal}) || !reflect.DeepEqual(merged["inbounds"], cloneMap(live)["inbounds"]) || !reflect.DeepEqual(live["dns"], merged["dns"]) || !reflect.DeepEqual(live["log"], merged["log"]) {
			t.Fatal("separate routing, credentials or independent settings changed")
		}
		var saved []any
		for _, v := range sliceAny(rt["rules"]) {
			r := v.(map[string]any)
			if !isSafetyBlockRule(r) && !(entryCatchAll(r) && slices.Equal(sliceStrings(r["inboundTag"]), []string{"entry"}) && r["vlessRoute"] != "62002") {
				saved = append(saved, v)
			}
		}
		if !reflect.DeepEqual(manual, saved) {
			t.Fatal("unrelated explicit route changed or lost priority")
		}
		after, _ := json.Marshal(live)
		if !slices.Equal(before, after) {
			t.Fatal("input modified")
		}
		live = merged
		before, _ = json.Marshal(live)
	}
}

func TestEntryCatchAllNeedsAnUnconditionalTarget(t *testing.T) {
	r := map[string]any{"type": "field", "network": "tcp,udp", "outboundTag": "out"}
	if !entryCatchAll(r) {
		t.Fatal("missing fallback")
	}
	for _, k := range []string{"port", "protocol", "ip", "ruleTag", "user", "domain", "balancerTag", "source", "attrs"} {
		conditional := cloneMap(r)
		conditional[k] = "custom"
		if entryCatchAll(conditional) {
			t.Fatal("conditional rule used as fallback", k)
		}
	}
	for _, v := range ru5SafetyBlockRules() {
		if !isSafetyBlockRule(v) {
			t.Fatal("standard rule not recognized")
		}
		v["user"] = []any{"local"}
		if isSafetyBlockRule(v) {
			t.Fatal("operator block marked for replacement")
		}
	}
}

func TestKeepClientConcurrency(t *testing.T) {
	p := geoassets.Recommended()
	template := func() map[string]any {
		return cloneMap(buildInjectTemplate(clientFlow, ConfiguratorModeInjectHosts, injectTopology{Relays: []injectRelayTarget{{}}}, bundleBalancerSettings{}, &p))
	}
	for _, enabled := range []bool{false, true} {
		live, compiled := template(), template()
		live["observatory"].(map[string]any)["enableConcurrency"] = enabled
		compiled["observatory"].(map[string]any)["enableConcurrency"] = !enabled
		out, err := clientDocument(clientFlow, live, compiled, &p)
		if err != nil || out["observatory"].(map[string]any)["enableConcurrency"] != enabled || compiled["observatory"].(map[string]any)["enableConcurrency"] != !enabled {
			t.Fatal("operator preference lost or approved plan mutated", err)
		}
		if err := keepClientConcurrency(live, compiled); err != nil || !reflect.DeepEqual(compiled["observatory"], out["observatory"]) {
			t.Fatal("full and client Apply disagree")
		}
	}
	live := template()
	live["observatory"].(map[string]any)["enableConcurrency"] = "true"
	if _, err := clientDocument(clientFlow, live, template(), &p); err == nil {
		t.Fatal("untyped choice silently replaced")
	}
}
