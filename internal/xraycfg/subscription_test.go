package xraycfg

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

const wireAccount = `{"id":"00000000-0000-c350-8000-000000000001","encryption":"none","flow":"xtls-rprx-vision"}`
const wirePeer = `{"address":"entry.example.org","port":9443,"users":[` + wireAccount + `]}`
const wireProfile = `{"remarks":"Example","routing":{"rules":[{"ruleTag":"AXO-GEO-IPS","outboundTag":"direct","ip":["10.0.0.0/8"]}]},
  "observatory":{"enableConcurrency":true},"metadata":{"ticket":9007199254740993},
  "outbounds":[{"tag":"AXO_EXAMPLE_R_-2","protocol":"vless","settings":{"vnext":[` + wirePeer + `]},
  "streamSettings":{"network":"raw","security":"tls","tlsSettings":{"serverName":"entry.example.org"}}},
  {"tag":"direct","protocol":"freedom"}]}`

func TestFlatSubscription(t *testing.T) {
	for _, list := range []bool{false, true} {
		src := wireProfile
		count := 1
		if list {
			src, count = "["+src+","+src+"]", 2
		}
		b := []byte(src)
		flat, n, err := FlatSubscription(b)
		if err != nil || n != count || string(b) != src || flat[0] != b[0] || !bytes.Contains(flat, []byte("9007199254740993")) {
			t.Fatal("wire representation, source or exact integer changed", err, n)
		}
		docs, err := ReadProfiles(flat)
		if err != nil || len(docs) != count {
			t.Fatal("wrong number of profiles")
		}
		for _, doc := range docs {
			outs := doc["outbounds"].([]any)
			v := outs[0].(map[string]any)
			st := v["settings"].(map[string]any)
			if len(st) != 5 || st["address"] != "entry.example.org" || st["id"] != "00000000-0000-c350-8000-000000000001" ||
				st["flow"] != Vision || !doc["observatory"].(map[string]any)["enableConcurrency"].(bool) || len(outs) != 2 ||
				outs[1].(map[string]any)["tag"] != "direct" {
				t.Fatal("flattening lost client settings")
			}
		}
		again, changed, err := FlatSubscription(flat)
		if err != nil || changed != 0 || !bytes.Equal(again, flat) {
			t.Fatal("second conversion rewrote the result")
		}
	}
}

func TestFlatSubscriptionAllOrNothing(t *testing.T) {
	sub := func(from, to string) string { return strings.Replace(wireProfile, from, to, 1) }
	for name, doc := range map[string]string{
		"double peer":      sub(wirePeer, wirePeer+","+wirePeer),
		"double account":   sub(wireAccount, wireAccount+","+wireAccount),
		"alias":            sub(`"port"`, `"Port":1,"port"`),
		"escaped":          sub(`"port"`, `"\u0070ort":1,"port"`),
		"mixed":            sub(`"vnext":`, `"id":"another","vnext":`),
		"unknown":          sub(`"users":`, `"unmapped":1,"users":`),
		"duplicate output": sub(`"tag":"direct"`, `"tag":"AXO_EXAMPLE_R_-2"`),
		"wrong protocol":   sub(`"vless"`, `"vmess"`),
		"unknown tag":      sub("AXO_EXAMPLE_R_-2", "test"),
		"unmanaged proxy":  strings.Replace(sub("AXO_EXAMPLE_R_-2", "proxy"), "AXO-GEO-IPS", "local", 1),
		"placeholder":      sub("entry.example.org", "0.0.0.0"),
		"placeholder v6":   sub("entry.example.org", "::"),
		"mapped zero":      sub("entry.example.org", "::ffff:0.0.0.0"),
		"user placeholder": sub("00000000-0000-c350-8000-000000000001", "{{USER}}"),
		"unknown network":  sub(`"network":"raw"`, `"network":"invalid"`),
		"port":             sub("9443", "9443.1"),
		"unrendered":       sub(`"remarks"`, `"remnawave":{"injectHosts":[]},"remarks"`),
		"missing account":  sub(wireAccount, "null"),
		"list entry":       "null",
	} {
		t.Run(name, func(t *testing.T) {
			b := []byte("[" + wireProfile + "," + doc + "]")
			v, n, err := FlatSubscription(b)
			if err == nil || v != nil || n != 0 || strings.Contains(err.Error(), "entry.example.org") {
				t.Fatal("unsafe or partial result")
			}
		})
	}
}

func TestReadProfilesStrict(t *testing.T) {
	for _, input := range []string{"", "null", "[]", "[1]", "{", `{"a":1,}`, `{"a":}`, `{"a":[1,]}`, "{} {}", "{}]", "[]garbage",
		`{"a":{"b":1,"B":2}}`, `{"bad":"` + "\xff" + `"}`,
		strings.Repeat("[", 67) + "{}" + strings.Repeat("]", 67),
		"[" + strings.Repeat("{},", 64) + "{}]", `{"a":[` + strings.Repeat("1,", 256<<10) + "1]}",
		strings.Repeat(" ", MaxSubscriptionBytes) + "{}"} {
		if _, err := ReadProfiles([]byte(input)); err == nil {
			t.Errorf("accepted ambiguous or unbounded profile, length %d", len(input))
		}
	}
}

func FuzzSubscriptionParser(f *testing.F) {
	for _, s := range []string{wireProfile, "[{}]", `{"a":8}`, "{} {}"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if profiles, err := ReadProfiles(data); err == nil && (!json.Valid(data) || len(profiles) == 0) {
			t.Fatal("accepted invalid JSON")
		}
		flat, _, err := FlatSubscription(data)
		if err != nil {
			if flat != nil {
				t.Fatal("partial output")
			}
			return
		}
		next, n, err := FlatSubscription(flat)
		if err != nil || n != 0 || !bytes.Equal(flat, next) {
			t.Fatal("changed on repetition")
		}
	})
}
