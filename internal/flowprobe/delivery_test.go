package flowprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/xraycfg"
)

func TestDeliverySharedDependencies(t *testing.T) {
	tests := []struct{ field, target, want string }{
		{"target", "127.0.0.1:8443", ""},
		{"target", "[::1]:8443", ""},
		{"dest", "localhost:8443", ""},
		{"target", "10.0.0.1:443", ""},
		{"target", "service.invalid:443", "service.invalid:443"},
		{"dest", "SERVICE.invalid.:443", "service.invalid:443"},
		{"target", "service.invalid:444", "service.invalid:444"},
	}
	var rows []DeliveredProfile
	index := dependencyIndex{}
	for n, tc := range tests {
		id := fmt.Sprintf("entry-%d", n)
		h := host{Address: id + ".example"}
		h.Inbound.ConfigProfileUUID, h.Inbound.ConfigProfileInboundUUID = id, id
		p := profile{Inbounds: []ref{{UUID: id, Tag: id}}}
		raw := fmt.Sprintf(`{"inbounds":[{"tag":%q,"streamSettings":{"security":"reality","realitySettings":{%q:%q}}}]}`, id, tc.field, tc.target)
		if err := json.Unmarshal([]byte(raw), &p.Config); err != nil {
			t.Fatal(err)
		}
		c := catalog{profiles: map[string]profile{id: p}}
		name := c.deliveryTarget(h)
		if name != tc.want {
			t.Fatalf("case %d: unexpected dependency", n)
		}
		rows = append(rows, DeliveredProfile{Index: n + 1})
		index.add(rows, h, name)
	}
	for i, r := range rows {
		shared := i == 4 || i == 5
		if r.SharedEntry || r.SharedTarget != shared || shared != (len(r.SharedWith) == 1) {
			t.Fatalf("incorrect shared target %d: %+v", i, r)
		}
	}
	if rows[4].SharedWith[0] != 6 || rows[5].SharedWith[0] != 5 {
		t.Fatal("wrong profile numbers")
	}
	for range 2 {
		index.add(rows, host{Address: "ENTRY-4.example."}, "")
	}
	if !rows[4].SharedEntry || !slices.Equal(rows[4].SharedWith, []int{6, 7}) || !slices.Equal(rows[6].SharedWith, []int{5}) {
		t.Fatal("duplicate profile or common address not recognized")
	}
	body, _ := json.Marshal(rows)
	if strings.Contains(string(body), "service.invalid") || strings.Contains(string(body), "entry-") {
		t.Fatal("private dependency returned")
	}
}

func TestInspectInjectedDelivery(t *testing.T) {
	const user = "00000000-0000-4000-8000-000000000001"
	const name = "private subject"
	const domain = "private.example.org"
	type obj = map[string]any
	main := host{UUID: user, Remark: name, Address: domain, SNI: domain, Host: domain, Port: 9443, Path: "/private", SecurityLayer: "DEFAULT", XrayJSONTemplateUUID: user}
	main.Inbound.ConfigProfileUUID, main.Inbound.ConfigProfileInboundUUID = user, user
	main.XHTTPExtra = json.RawMessage(`{"xmux":{"hKeepAlivePeriod":30,"hMaxReusableSecs":"180-300"}}`)
	const group = "AXO_TESTCASE_R_"
	makeGroup := func() obj {
		return obj{"selectFrom": "HIDDEN", "tagPrefix": group, "selector": obj{"type": "remarkRegex", "pattern": "^axo_testcase_r_"}}
	}
	obs := obj{"enableConcurrency": true, "subjectSelector": []any{group}}
	senders := []host{main}
	for i := range 4 {
		h := main
		h.UUID = fmt.Sprintf("00000000-0000-4000-8000-%012d", i+2)
		h.XrayJSONTemplateUUID = ""
		h.IsHidden = true
		h.Remark = fmt.Sprintf("axo_testcase_r_bridge%d", i)
		h.VlessRouteID = 60000 + i
		senders = append(senders, h)
	}
	for _, scenario := range []string{"ok", "legacy", "wrong_id", "missing", "extra", "mixed", "unbound", "shadow", "changed_observer", "selector", "repeated", "overlap", "foreign_static", "bad_fallback", "rewired_static", "missing_static"} {
		t.Run(scenario, func(t *testing.T) {
			var outs []any
			for i := 3; i >= 0; i-- {
				id := routeUser(user, 60000+i)
				if i == 2 && scenario == "wrong_id" {
					id = user
				}
				st := xraycfg.VLESS(domain, 9443, id, "")
				if i == 2 && (scenario == "legacy" || scenario == "mixed") {
					st = obj{"vnext": []any{obj{"address": domain, "port": 9443, "users": []any{obj{"id": id, "encryption": "none"}}}}}
					if scenario == "mixed" {
						st["id"] = user
					}
				}
				x := obj{"mode": "auto", "host": domain, "path": "/private", "xmux": obj{"hKeepAlivePeriod": 30, "hMaxReusableSecs": "180-300"}}
				if i == 2 && scenario == "shadow" {
					x["extra"] = obj{}
				}
				if i == 2 && scenario == "missing" {
					continue
				}
				tag := group
				if i > 0 {
					tag += fmt.Sprintf("-%d", i+1)
				} else if scenario == "bad_fallback" {
					tag += "-1"
				}
				outs = append(outs, obj{"protocol": "vless", "tag": tag, "settings": st, "streamSettings": obj{
					"network": "xhttp", "security": "tls", "xhttpSettings": x,
					"tlsSettings": obj{"serverName": domain, "fingerprint": "firefox", "alpn": []any{"h2"}},
				}})
			}
			if scenario == "extra" {
				outs = append(outs, obj{"protocol": "http", "tag": "other"})
			}
			if scenario == "repeated" {
				outs = append(outs, outs[0])
			}
			static := []any{obj{"tag": "block", "protocol": "blackhole"}}
			switch scenario {
			case "missing_static":
			case "rewired_static":
				outs = append(outs, obj{"tag": "block", "protocol": "freedom"})
			default:
				outs = append(outs, static...)
			}
			if scenario == "foreign_static" {
				outs = append([]any{obj{"tag": "other", "protocol": "freedom"}}, outs...)
			}
			profile := obj{"remarks": name, "outbounds": outs, "observatory": obs}
			if scenario == "unbound" {
				profile["remarks"] = "foreign"
			}
			if scenario == "changed_observer" {
				profile["observatory"] = obj{"enableConcurrency": false}
			}
			group := makeGroup()
			if scenario == "selector" {
				group["selector"] = obj{"type": "remarkRegex", "pattern": ".*"}
			}
			groups := []any{group}
			if scenario == "overlap" {
				groups = append(groups, group)
			}
			counts := map[string]int{}
			read := func(_ context.Context, path string, reply any) error {
				counts[path]++
				var data any
				switch path {
				case "/hosts":
					data = senders
				case "/subscription-templates/" + user:
					data = obj{"uuid": user, "templateType": "XRAY_JSON", "templateJson": obj{"outbounds": static, "observatory": obs, "remnawave": obj{"injectHosts": groups}}}
				case "/config-profiles/" + user:
					data = obj{"uuid": user, "inbounds": []ref{{UUID: user, Tag: "entry"}}, "config": obj{"inbounds": []any{obj{"tag": "entry", "protocol": "vless", "port": 9443, "settings": obj{"decryption": "none"},
						"streamSettings": obj{"network": "xhttp", "security": "tls", "tlsSettings": obj{"serverName": domain, "alpn": []any{"h2"}}, "xhttpSettings": obj{"mode": "auto", "path": "/private", "host": domain}},
					}}}}
				default:
					t.Fatal("unexpected catalog read")
				}
				body, err := json.Marshal(data)
				if err != nil {
					t.Fatal(err)
				}
				return json.Unmarshal(body, reply)
			}
			d := InspectDelivery(t.Context(), user, []obj{profile}, read)
			if d.OK() != (scenario == "ok" || scenario == "legacy") || (d.Legacy == 1) != (scenario == "legacy") {
				t.Fatalf("incorrect verdict %+v", d)
			}
			if d.OK() && (d.Matched != 4 || !d.Profiles[0].SharedEntry || counts["/config-profiles/"+user] != 1) {
				t.Fatal("missing route or catalog cache")
			}
			if scenario == "shadow" {
				r := d.Profiles[0].Routes[1]
				if !r.XMUX.Shadowed || !r.XMUX.Defaults || !slices.Equal(r.Differences, []string{"xmux"}) {
					t.Fatal(r)
				}
			}
			raw, err := json.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			for _, private := range []string{domain, name, "private", user, routeUser(user, 60002), "bridge", "AXO_TESTCASE"} {
				if strings.Contains(string(raw), private) {
					t.Fatal("delivery contained source fields")
				}
			}
		})
	}
}
