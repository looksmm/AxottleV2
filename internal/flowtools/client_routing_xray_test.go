package flowtools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2/internal/geoassets"
	"golang.org/x/net/proxy"
)

// Exercise the actual wire JSON. Four primary exits, four relays and one
// AI exit yield 4 + 16 + 1 + 4 outbounds ahead of the template's own list.
func prependTestHosts(t *testing.T, policy geoassets.Policy, primary, reserve, aiReserve int) map[string]any {
	t.Helper()
	topo := injectTopology{
		PrimaryExits: make([]injectExitTarget, 4), Relays: make([]injectRelayTarget, 4),
		AIExits: []injectExitTarget{{}}, AIDomains: []string{"domain:google.com", "geosite:google-gemini"},
	}
	cfg := bundleBalancerSettings{PingConfig: map[string]any{
		"destination": "https://www.gstatic.com/generate_204", "httpMethod": "HEAD",
		"interval": "60s", "sampling": 2, "timeout": "3s",
	}}
	doc := cloneMap(buildInjectTemplate("a110a110", ConfiguratorModeInjectHosts, topo, cfg, &policy))
	groups := sliceAny(doc["remnawave"].(map[string]any)["injectHosts"])
	if len(groups) != 4 {
		t.Fatal("incomplete host selection", groups)
	}
	var added []any
	for i, group := range groups {
		prefix := group.(map[string]any)["tagPrefix"].(string)
		port := primary
		switch prefix {
		case "AXO_A110A110_R_":
			port = reserve
		case "AXO_A110A110_AI_R_":
			port = aiReserve
		}
		for n := 1; n <= []int{4, 16, 1, 4}[i]; n++ {
			tag := prefix
			if n > 1 {
				tag += fmt.Sprintf("-%d", n)
			}
			server := map[string]any{"address": "127.0.0.1", "port": port, "users": []any{
				map[string]any{"id": "00000000-0000-4000-8000-000000000001", "encryption": "none"},
			}}
			added = append(added, map[string]any{"protocol": "vless", "tag": tag, "settings": map[string]any{"vnext": []any{server}}})
		}
	}
	doc["outbounds"] = append(added, sliceAny(doc["outbounds"])...)
	delete(doc, "remnawave")
	return cloneMap(doc)
}

func clientTestPolicy() geoassets.Policy {
	p := geoassets.Recommended()
	p.Default, p.Strategy, p.Tag = true, "IPIfNonMatch", geoassets.InlineTag
	p.DirectDNS, p.ProxyDNS, p.FallbackDNS = "yandex", "cloudflare", "google"
	p.Domains = append(p.Domains, geoassets.RussianZones)
	return p
}

func TestInjectedClientPrepend(t *testing.T) {
	p := clientTestPolicy()
	p.Layered, p.Tag = true, "202612121847"
	p.IPs = append(p.IPs, "geoip:ru")
	p.Domains = append(p.Domains, "geosite:category-ru")
	doc := prependTestHosts(t, p, 20001, 20002, 20003)
	obs := doc["observatory"].(map[string]any)
	if doc["burstObservatory"] != nil || obs["probeURL"] != "https://www.gstatic.com/generate_204" ||
		obs["probeInterval"] != "60s" || obs["enableConcurrency"] != false ||
		!slices.Equal(sliceStrings(obs["subjectSelector"]), []string{"AXO_A110A110_D_", "AXO_A110A110_R_", "AXO_A110A110_AI_D_", "AXO_A110A110_AI_R_"}) {
		t.Fatal("invalid serialized client observatory", obs)
	}
	rt := doc["routing"].(map[string]any)
	out := sliceAny(doc["outbounds"])
	if out[0].(map[string]any)["tag"] != "AXO_A110A110_D_" || out[25].(map[string]any)["tag"] != "direct" || rt["domainStrategy"] != "AsIs" || rt["domainMatcher"] != "hybrid" {
		t.Fatal("unexpected injection order or strategy")
	}
	if raw, _ := json.Marshal(doc); bytes.Contains(raw, []byte("axo-geo-fallback")) || bytes.Contains(raw, []byte("axo-geo-unresolved")) {
		t.Fatal("fallback still depends on the first outbound")
	}
	rules := sliceAny(rt["rules"])
	last := rules[len(rules)-1].(map[string]any)
	if len(last) != 4 || last["ruleTag"] != "AXO-GEO-DEFAULT" || last["network"] != "tcp,udp" || last["balancerTag"] != "axo-primary" {
		t.Fatal("conditional default", last)
	}
	idx := map[string]int{}
	for i, v := range rules {
		rule := v.(map[string]any)
		tag := stringVal(rule["ruleTag"])
		if tag != "" && idx[tag] != 0 {
			t.Fatal("duplicate rule", tag)
		}
		idx[tag] = i + 1
		switch tag {
		case "AXO-CLIENT-AI":
			if rule["balancerTag"] != "axo-ai" || !slices.Contains(sliceStrings(rule["domain"]), "full:waa-pa.clients6.google.com") {
				t.Fatal("Gemini BotGuard must use the AI pool")
			}
		case "AXO-GEO-IPS":
			if rule["outboundTag"] != "direct" || !slices.Equal(sliceStrings(rule["ip"]), geoassets.Recommended().IPs) {
				t.Fatal("missing LAN networks", rule)
			}
		case "AXO-GEO-IPV6-BLOCK":
			if rule["outboundTag"] != "axo-block" || !slices.Equal(sliceStrings(rule["ip"]), []string{"::/0"}) {
				t.Fatal("bad IPv6 block", rule)
			}
		case "AXO-GEO-FILE-DIRECT-IP":
			if rule["outboundTag"] != "direct" || !slices.Equal(sliceStrings(rule["ip"]), []string{"geoip:ru"}) {
				t.Fatal("lost direct GeoIP", rule)
			}
		case "AXO-GEO-DNS-OUT":
			if rule["port"] != "53" || rule["outboundTag"] != "axo-dns-out" || rule["network"] != "tcp,udp" {
				t.Fatal("bad DNS rule", rule)
			}
		}
	}
	if idx["AXO-GEO-DNS-PROXY"] == 0 || idx["AXO-GEO-DNS-PROXY"]+1 != idx["AXO-GEO-DNS-OUT"] || idx["AXO-GEO-DNS-OUT"] >= idx["AXO-CLIENT-AI"] {
		t.Fatal("DNS must be intercepted before ordinary traffic", idx)
	}
	if idx["AXO-CLIENT-AI"] >= idx["AXO-GEO-IPS"] || idx["AXO-GEO-IPS"]+1 != idx["AXO-GEO-IPV6-BLOCK"] || idx["AXO-GEO-FILE-DIRECT-IP"] == 0 {
		t.Fatal("private IP precedence", idx)
	}
}

// XRAY_BIN=/path/to/xray go test ./internal/flowtools -run TestXrayInjected -count=1
// Use only loopback sockets. With no healthy samples the first VLESS must
// lose to the primary balancer's loopback and its reserve group.
func TestXrayInjected(t *testing.T) {
	bin := os.Getenv("XRAY_BIN")
	if bin == "" {
		var err error
		if bin, err = exec.LookPath("xray"); err != nil {
			t.Skip("set XRAY_BIN to run the local Xray integration")
		}
	}
	listen := func(address string) *net.TCPListener {
		t.Helper()
		l, err := net.Listen("tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l.(*net.TCPListener)
	}
	local := listen("[::1]:0")
	first := listen("127.0.0.1:0")
	reserve := listen("127.0.0.1:0")
	aiReserve := listen("127.0.0.1:0")
	port := func(l *net.TCPListener) int { return l.Addr().(*net.TCPAddr).Port }
	doc := prependTestHosts(t, clientTestPolicy(), port(first), port(reserve), port(aiReserve))
	socks := listen("127.0.0.1:0")
	in := sliceAny(doc["inbounds"])[0].(map[string]any)
	in["port"] = port(socks)
	doc["inbounds"] = []any{in}
	obs := doc["observatory"].(map[string]any)
	obs["subjectSelector"] = []string{"unused-test-selector"}
	obs["probeURL"] = "http://127.0.0.1:1/"
	doc["dns"] = map[string]any{"servers": []any{map[string]any{"address": "127.0.0.1", "port": port(first)}}}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "run", "-config", "stdin:")
	cmd.Stdin = bytes.NewReader(raw)
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	addr := socks.Addr().String()
	socks.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		cmd.Wait()
		if t.Failed() {
			t.Log(log.String())
		}
	}()
	dial, err := proxy.SOCKS5("tcp", addr, nil, &net.Dialer{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		if ctx.Err() != nil {
			t.Fatal("Xray did not start", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	send := func(target string, want *net.TCPListener) string {
		t.Helper()
		c, err := dial.(proxy.ContextDialer).DialContext(ctx, "tcp", target)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		const marker = "local-routing-check"
		if _, err := c.Write([]byte(marker)); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		want.SetDeadline(deadline)
		peer, err := want.Accept()
		if err != nil {
			t.Fatalf("%s missed expected listener %s: %v", target, want.Addr(), err)
		}
		defer peer.Close()
		peer.SetDeadline(deadline)
		var data strings.Builder
		var b [512]byte
		for data.Len() < 2048 {
			n, err := peer.Read(b[:])
			data.Write(b[:n])
			if strings.Contains(data.String(), marker) {
				return data.String()
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		t.Fatal("missing probe payload")
		return ""
	}
	if raw := send("missing.invalid:443", reserve); !strings.Contains(raw, "missing.invalid") {
		t.Fatal("unresolved domain missing at reserve")
	}
	send("waa-pa.clients6.google.com:443", aiReserve)
	send("sub.waa-pa.clients6.google.com:443", reserve)
	if raw := send(local.Addr().String(), local); raw != "local-routing-check" {
		t.Fatal("IPv6 loopback did not go direct")
	}
}
