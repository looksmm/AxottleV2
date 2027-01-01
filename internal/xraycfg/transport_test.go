package xraycfg

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestEffectiveXMUX(t *testing.T) {
	for _, tc := range []struct {
		input, source, life     string
		keep                    int
		shadow, defaults, split bool
	}{
		{`{}`, "engine", "", 0, false, true, false},
		{`{"xmux":{"hKeepAlivePeriod":30,"hMaxReusableSecs":"180-300"}}`, "settings", "180-300", 30, false, false, false},
		{`{"xmux":{"hKeepAlivePeriod":30},"extra":{}}`, "extra", "", 0, true, true, false},
		{`{"xmux":{"maxConnections":4},"extra":null}`, "extra", "", 0, true, true, false},
		{`{"xmux":{"maxConnections":0,"maxConcurrency":"0","hKeepAlivePeriod":0}}`, "settings", "", 0, false, true, false},
		{`{"xmux":{"hMaxReusableSecs":"900-1800"},"extra":{"xmux":{"hKeepAlivePeriod":30}}}`, "extra", "", 30, true, false, false},
		{`{"extra":{"xmux":{"hKeepAlivePeriod":-1},"downloadSettings":{}}}`, "extra", "", -1, false, false, true},
		{`{"downloadSettings":{},"extra":{"xmux":{"maxConnections":"1"}}}`, "extra", "", 0, false, false, false},
	} {
		var m map[string]any
		if err := json.Unmarshal([]byte(tc.input), &m); err != nil {
			t.Fatal(err)
		}
		r, split, err := XHTTP(m)
		if err != nil || r.Source != tc.source || r.Values.Lifetime != tc.life || r.Values.KeepAlive != tc.keep || r.Shadowed != tc.shadow || r.Defaults != tc.defaults || split != tc.split {
			t.Errorf("%s unexpected effective mux %#v, %v", tc.input, r, err)
		}
	}
	for _, data := range []string{`{"extra":42}`, `{"xmux":{"maxConcurrency":3,"maxConnections":1}}`, `{"xmux":{"other":"private"}}`} {
		var m map[string]any
		json.Unmarshal([]byte(data), &m)
		if _, _, err := XHTTP(m); err == nil {
			t.Error("accepted invalid XMUX")
		}
	}
}

func TestXHTTPModeMatrix(t *testing.T) {
	for listener, allowed := range map[string][]string{
		"":           {"packet-up", "stream-up", "stream-one"},
		"auto":       {"packet-up", "stream-up", "stream-one"},
		"packet-up":  {"packet-up"},
		"stream-up":  {"stream-up", "stream-one"},
		"stream-one": {"stream-one"},
		"invalid":    {},
	} {
		for _, resolved := range []string{"", "auto", "invalid", "packet-up", "stream-up", "stream-one"} {
			if AcceptsMode(listener, resolved) != slices.Contains(allowed, resolved) {
				t.Errorf("server %q client %q", listener, resolved)
			}
		}
	}
	if ClientMode("auto", "reality", false) != "stream-one" || ClientMode("", "reality", true) != "stream-up" ||
		ClientMode("auto", "tls", false) != "packet-up" || ClientMode("stream-one", "tls", true) != "" || ClientMode("bad", "reality", false) != "" {
		t.Fatal("incorrect local selection")
	}
	if SupportsALPN("xhttp", "stream-one", []string{"http/1.1"}) || !SupportsALPN("xhttp", "packet-up", []string{"http/1.1"}) ||
		SupportsALPN("grpc", "", []string{"http/1.1"}) || SupportsALPN("ws", "", []string{"h2"}) || !SupportsALPN("xhttp", "stream-one", []string{"h2"}) {
		t.Fatal("HTTP legs confused")
	}
	for _, network := range []string{"xhttp", "ws", "grpc", "raw", "tcp"} {
		for _, security := range []string{"none", "tls", "reality"} {
			if ValidFlow(network, security, Vision) != ((network == "raw" || network == "tcp") && security != "none") {
				t.Fatalf("%s %s", network, security)
			}
		}
	}
}

func TestProjectedTransport(t *testing.T) {
	build := func() map[string]any {
		return map[string]any{
			"protocol": "vless", "settings": VLESS("edge.example", 2053, "test", ""),
			"streamSettings": map[string]any{
				"security": "reality", "network": "xhttp",
				"realitySettings": map[string]any{"serverName": "server.example", "shortId": "ab", "publicKey": "fixture", "fingerprint": "chrome"},
				"xhttpSettings":   map[string]any{"mode": "auto", "path": "/stream", "host": "host.example", "xmux": map[string]any{"maxConnections": 3}},
			},
		}
	}
	original, err := Project(build())
	if err != nil || original.Facts().Effective != "stream-one" {
		t.Fatal(err)
	}
	if _, err := json.Marshal(original); err == nil {
		t.Fatal("private projection may not be returned")
	}
	for _, tc := range []struct {
		part, key, field string
		value            any
	}{
		{"settings", "id", "account_route", "other"},
		{"settings", "port", "port", 8443},
		{"settings", "address", "address", "new.example"},
		{"realitySettings", "serverName", "sni", "other"},
		{"realitySettings", "fingerprint", "fingerprint", "firefox"},
		{"realitySettings", "shortId", "reality", "ef"},
		{"realitySettings", "publicKey", "reality", "alternate"},
		{"xhttpSettings", "path", "path", "/other"},
		{"xhttpSettings", "host", "host", "new.example"},
		{"xhttpSettings", "mode", "mode", "stream-up"},
		{"xhttpSettings", "extra", "xmux", map[string]any{}},
	} {
		doc := build()
		if tc.part != "settings" {
			doc = doc["streamSettings"].(map[string]any)
		}
		part := doc[tc.part].(map[string]any)
		part[tc.key] = tc.value
		other := build()
		if tc.part == "settings" {
			other["settings"] = part
		} else {
			other["streamSettings"] = doc
		}
		got, err := Project(other)
		if err != nil || !slices.Equal(original.Differences(got), []string{tc.field}) {
			t.Error(tc.field, err, original.Differences(got))
		}
	}
}
