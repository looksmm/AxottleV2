package xraycfg

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestSingleDestination(t *testing.T) {
	for _, protocol := range []string{"vless", "socks", "http", "trojan", "shadowsocks", "hysteria"} {
		t.Run(protocol, func(t *testing.T) {
			flat := map[string]any{"address": "example.org", "port": 443}
			peer := map[string]any{"address": "example.org", "port": 443}
			list := "servers"
			switch protocol {
			case "vless":
				list = "vnext"
				flat = VLESS("example.org", 443, "fixture", "xtls-rprx-vision")
				flat["level"] = 2
				peer["users"] = []any{map[string]any{"id": "fixture", "flow": "xtls-rprx-vision", "encryption": "none", "level": 2}}
			case "socks", "http":
				flat["user"], flat["pass"] = "test", "example"
				peer["users"] = []map[string]any{{"user": "test", "pass": "example"}}
			case "shadowsocks", "trojan":
				flat["password"], peer["password"] = "test", "test"
			}
			layouts := []map[string]any{flat}
			if protocol != "hysteria" {
				layouts = append(layouts, map[string]any{list: []any{peer}})
			}
			for _, in := range layouts {
				before, _ := json.Marshal(in)
				got, err := Single(protocol, in)
				if err != nil || !reflect.DeepEqual(got, flat) {
					t.Fatal("account or destination changed", err)
				}
				got["address"] = "new.example"
				after, _ := json.Marshal(in)
				if string(before) != string(after) {
					t.Fatal("mutated input")
				}
			}
		})
	}
}

func TestSingleRejectsAmbiguousSettings(t *testing.T) {
	for _, raw := range []string{
		`null`, `{}`, `{"vnext":null}`, `{"vnext":[]}`, `{"vnext":[null]}`, `{"vnext":[{},{}]}`,
		`{"vnext":[{"users":[{},{}]}]}`, `{"vnext":[{"users":[null]}]}`,
		`{"vnext":[{"users":[{"address":"other"}]}]}`, `{"vnext":[{}],"id":"test"}`,
		`{"vnext":[{}],"port":1}`, `{"vnext":[{}],"Address":"other"}`, `{"VNext":[{}]}`,
		`{"vnext":[{"address":"one","Address":"two"}]}`, `{"vnext":[{"Users":[{}]}]}`,
		`{"vnext":[{"flow":"vision"}]}`, `{"vnext":[{"users":[{"id":"one","Id":"two"}]}]}`,
		`{"vnext":[{}],"servers":[{}]}`, `{"users":[{}]}`, `{"servers":[{}]}`,
		`{"vnext":[{"users":[{"level":1}]}],"level":2}`,
	} {
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		if _, err := Single("vless", m); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, raw := range []any{-1, 0, 65536, 1.5, "443", json.Number("65536"), json.Number("1.2"), nil} {
		if Port(raw) != 0 {
			t.Errorf("accepted port %v", raw)
		}
	}
	for _, raw := range []any{443, 443.0, json.Number("443")} {
		if Port(raw) != 443 {
			t.Errorf("rejected port %v", raw)
		}
	}
}
