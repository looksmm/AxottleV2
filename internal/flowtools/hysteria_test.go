package flowtools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"
)

func hyFixture() dcCompileInput {
	in := balancedPoolInput()
	in.Bundle.Mode = "standalone"
	in.Blocks = []dcBlock{in.Blocks[0], in.Blocks[1], in.Blocks[4]}
	in.Blocks[1].Data = map[string]any{
		"assigned_node_ids": []any{"primary"}, "protocol_template": "hysteria2", "security": "tls", "transport": "hysteria",
		"advanced": map[string]any{"port": 443}, "tls": map[string]any{"serverName": "edge.example.org", "alpn": []any{"h3"}, "minVersion": "1.3", "maxVersion": "1.3"},
		"hysteria": map[string]any{"congestion": "bbr", "maxIdleTimeout": 30, "keepAlivePeriod": 10, "maxIncomingStreams": 1024, "maxStreamReceiveWindow": 8388608, "initStreamReceiveWindow": 8388608, "maxConnectionReceiveWindow": 20971520, "initConnectionReceiveWindow": 20971520, "disablePathMTUDiscovery": false},
	}
	in.Nodes = map[string]nodeMeta{"primary": {Name: "Edge", ID: "primary", IP: "192.0.2.1", Domain: "edge.example.org"}}
	in.Edges = []dcEdge{{SourceBlockID: "gw-1", TargetBlockID: "entry-1"}, {SourceBlockID: "entry-1", TargetBlockID: "inet-1"}}
	in.Pools = nil
	return in
}

func hyFragment(t *testing.T) (map[string]any, map[string]any) {
	t.Helper()
	plan, supported, err := buildDirectCompilePlan(hyFixture())
	if err != nil || !supported || plan["status"] != "compiled" {
		t.Fatal(err, plan["issues"])
	}
	profile := cloneMap(plan)["profiles"].([]any)[0].(map[string]any)
	body := profile["body"].(map[string]any)
	return body, body["inbounds"].([]any)[0].(map[string]any)
}

func TestHysteriaCompiler(t *testing.T) {
	_, in := hyFragment(t)
	ensureEntryInboundCredentials(in, nil)
	settings := cloneMap(in["settings"])
	ss := cloneMap(in["streamSettings"])
	tls := cloneMap(ss["tlsSettings"])
	cert := cloneMap(sliceAny(tls["certificates"])[0])
	if !isHysteria(in) || ss["network"] != "hysteria" || ss["security"] != "tls" || settings["users"] != nil || settings["clients"] == nil || intVal(settings["version"]) != 2 || intVal(cloneMap(ss["hysteriaSettings"])["version"]) != 2 || cert["certificateFile"] != "/etc/letsencrypt/live/edge.example.org/fullchain.pem" || tls["fingerprint"] != nil || !slices.Equal(sliceStrings(tls["alpn"]), []string{"h3"}) {
		t.Fatal("incorrect Hysteria2 listener")
	}
	if !reflect.DeepEqual(cloneMap(cloneMap(ss["finalmask"])["quicParams"]), cloneMap(hyFixture().Blocks[1].Data["hysteria"])) {
		t.Fatal("lost QUIC parameters")
	}
	for _, change := range []func(map[string]any){
		func(m map[string]any) { m["security"] = "reality" },
		func(m map[string]any) { m["transport"] = "xhttp" },
		func(m map[string]any) { m["tls"] = map[string]any{"keyFile": "/tmp/key"} },
		func(m map[string]any) { m["advanced"] = map[string]any{"port": 22} },
		func(m map[string]any) { m["protocol_template"] = "trojan_tls"; m["transport"] = "raw" },
		func(m map[string]any) { m["protocol_template"] = "vless"; m["transport"] = "unknown" },
	} {
		f := hyFixture()
		change(f.Blocks[1].Data)
		p, ok, e := buildDirectCompilePlan(f)
		if e != nil || !ok || p["status"] != "failed" {
			t.Fatal("accepted invalid input")
		}
	}
}

func TestHysteriaCoexistsWithTCP(t *testing.T) {
	body, in := hyFragment(t)
	tag := stringVal(in["tag"])
	tcp := map[string]any{"tag": "entry-legacy", "listen": "0.0.0.0", "port": 443, "protocol": "vless", "streamSettings": map[string]any{"network": "xhttp", "security": "reality"}}
	other := map[string]any{"inboundTag": []any{"entry-legacy"}, "vlessRoute": "61001", "outboundTag": "OTHER", "type": "field", "network": "tcp,udp"}
	existing := cloneMap(map[string]any{"inbounds": []any{tcp}, "routing": map[string]any{"rules": []any{other}}})
	for i := 0; i < 2; i++ {
		m, active, e := mergeEntryWithPing(existing, body, "edge.example.org", tag, 443, "61002", false)
		if e != nil || active != tag {
			t.Fatal(e)
		}
		ins := sliceAny(m["inbounds"])
		rules := sliceAny(cloneMap(m["routing"])["rules"])
		if len(ins) != 2 || !reflect.DeepEqual(ins[0], cloneMap(tcp)) || !reflect.DeepEqual(ins[1], in) || len(rules) != 2 || !reflect.DeepEqual(rules[0], other) || cloneMap(rules[1])["vlessRoute"] != nil {
			t.Fatal("shared profile drift", rules)
		}
		existing = m
	}
	tcpBody := cloneMap(map[string]any{"inbounds": []any{tcp}, "routing": map[string]any{"rules": []any{other}}})
	m, active, e := mergeSharedEntryConfig(existing, tcpBody, "edge.example.org", "entry-legacy", 443, "61001")
	if e != nil || active != "entry-legacy" || len(sliceAny(m["inbounds"])) != 2 || !reflect.DeepEqual(sliceAny(m["inbounds"])[1], in) {
		t.Fatal("TCP apply lost UDP", e)
	}
	if _, _, e = mergeSharedEntryConfig(existing, body, "edge.example.org", "invalid", 443, "61002"); e == nil {
		t.Fatal("accepted wrong tag")
	}
}

func TestHysteriaUDPSelection(t *testing.T) {
	_, in := hyFragment(t)
	live := map[string]any{"inbounds": []any{map[string]any{"protocol": "vless", "port": 443}}}
	held := portInspectState{OccupiedByOther: true}
	idle := portInspectState{Free: true}
	xray := portInspectState{OwnedByXray: true}
	for _, tc := range []struct {
		ports map[int]portInspectState
		want  int
	}{
		{map[int]portInspectState{443: idle}, 443}, {map[int]portInspectState{443: held, 2053: idle}, 2053},
		{map[int]portInspectState{443: xray, 2053: held, 8443: idle}, 8443}, {map[int]portInspectState{443: held}, 0}, {map[int]portInspectState{2053: idle}, 0},
	} {
		got, err := chooseUDPPort(in, live, tc.ports)
		if got != tc.want || (err != nil) != (got == 0) {
			t.Fatal(got, err)
		}
	}
	live["inbounds"] = []any{in}
	if p, e := chooseUDPPort(in, live, map[int]portInspectState{443: xray}); e != nil || p != 443 {
		t.Fatal(p, e)
	}
}

func TestHysteriaInspection(t *testing.T) {
	s := LocalReality{PostTask: func(_ *http.Request, _ string, body, resp any) int {
		raw := cloneMap(body)
		q := sliceAny(cloneMap(raw["payload"])["targets"])
		if len(q) != 3 || cloneMap(q[0])["protocol"] != "udp" {
			t.Fatal(body)
		}
		*resp.(*firewallTask) = firewallTask{ID: "inspect", Node: "n", Kind: "listener.inspect", Status: "succeeded", Result: json.RawMessage(`{"targets":[{"port":443,"protocol":"tcp","supported":true,"free":true},{"port":2053,"protocol":"udp","supported":true},{"port":8443,"protocol":"udp","supported":true,"free":true}]}`)}
		return 200
	}}
	r := httptest.NewRequest("POST", "/", nil)
	got := s.inspectPorts(r, nil, "n", []int{443, 2053, 8443}, "udp")
	if len(got) != 1 || !got[8443].Free {
		t.Fatal(got)
	}
}

func TestHysteriaRollback(t *testing.T) {
	var n remnaNode
	n.UUID = "node"
	n.ConfigProfile.ActiveConfigProfileUUID = "profile"
	n.ConfigProfile.ActiveInbounds = []remnaInboundRef{{"a", "tcp"}}
	old := profileGuard{node: n, live: remnaConfigProfile{UUID: "profile", Config: map[string]any{"mode": "old"}}}
	after := old
	after.live.Config = map[string]any{"mode": "new"}
	after.node.ConfigProfile.ActiveInbounds = append(slices.Clone(n.ConfigProfile.ActiveInbounds), remnaInboundRef{"b", "hy"})
	current := after
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(x any) { _ = json.NewEncoder(w).Encode(map[string]any{"response": x}) }
		switch r.Method + " " + r.URL.Path {
		case "GET /api/nodes/node":
			reply(current.node)
		case "GET /api/config-profiles/profile":
			reply(current.live)
		case "PATCH /api/config-profiles":
			current.live = old.live
			reply(current.live)
		case "PATCH /api/nodes":
			current.node = old.node
			reply(current.node)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	rw := remnawaveClient{base: srv.URL, http: srv.Client()}
	current.live.Config = map[string]any{"mode": "changed"}
	if rw.restoreBoundProfile(t.Context(), old, after) == nil || !sameBinding(current.node, after.node) {
		t.Fatal("concurrent change overwritten")
	}
	current = after
	if e := rw.restoreBoundProfile(t.Context(), old, after); e != nil || !reflect.DeepEqual(current, old) {
		t.Fatal("not restored", e)
	}
	rules := []udpRule{{To: "443/tcp", From: "Anywhere", Number: "1", Action: "ALLOW IN"}}
	updated := append(slices.Clone(rules), udpRule{To: "443/udp", From: "Anywhere", Number: "2", Action: "ALLOW IN"})
	if d, e := addedUDP(rules, updated, 443); e != nil || !slices.Equal(d, []int{2}) {
		t.Fatal(d, e)
	}
	updated[1].To = "22/tcp"
	if _, e := addedUDP(rules, updated, 443); e == nil {
		t.Fatal("accepted unrelated rule")
	}
}

func TestHysteriaMigratesExistingHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		if r.Method != "PATCH" || r.URL.Path != "/api/hosts" || json.NewDecoder(r.Body).Decode(&m) != nil || m["uuid"] != "existing" || m["alpn"] != "h3" || cloneMap(m["inbound"])["configProfileInboundUuid"] != "udp" {
			t.Error("wrong host migration")
			w.WriteHeader(400)
			return
		}
		for _, k := range []string{"path", "host", "vlessRouteId", "fingerprint"} {
			if v, ok := m[k]; !ok || v != nil {
				t.Errorf("%s not cleared", k)
			}
		}
		if _, ok := m["viewPosition"]; ok {
			t.Error("unexpected reorder")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"uuid": "existing"}})
	}))
	defer srv.Close()
	rw := remnawaveClient{base: srv.URL, http: srv.Client()}
	id, e := rw.writeHost(t.Context(), "existing", hostUpsertParams{Hysteria: true, VlessRouteID: 63001, Path: "/", Fingerprint: "firefox", InboundUUID: "udp", ProfileUUID: "profile", Port: 443})
	if e != nil || id != "existing" {
		t.Fatal(id, e)
	}
}
