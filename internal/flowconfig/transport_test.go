package flowconfig

import (
	"encoding/json"
	"testing"
)

func TestXHTTPClientOptions(t *testing.T) {
	v := XHTTP{Managed: true, Mode: "stream-one", Connections: "2-6", Reuse: "300-600", KeepAlive: 600, Padding: "100-1000"}
	if !v.Valid() {
		t.Fatal(v)
	}
	for _, x := range []XHTTP{{Mode: "auto"}, {Managed: true, Connections: "65"}, {Managed: true, Padding: "0-400"}, {Managed: true, Requests: "400-300"}, {Managed: true, Connections: "2", Concurrency: "3"}, {Managed: true, KeepAlive: -2}} {
		if x.Valid() {
			t.Fatal(x)
		}
	}
	prev := map[string]any{"path": "/keep", "xmux": map[string]any{"maxConcurrency": "8", "custom": 3}}
	out := v.Extra(prev)
	m := out["xmux"].(map[string]any)
	if out["path"] != "/keep" || m["custom"] != 3 || m["maxConcurrency"] != nil || m["maxConnections"] != "2-6" || m["hKeepAlivePeriod"] != 600 {
		t.Fatal(out)
	}
	toStreams := XHTTP{Managed: true, Concurrency: "16-32", KeepAlive: 600}
	streams := toStreams.Extra(out)
	if x := streams["xmux"].(map[string]any); x["maxConnections"] != nil || x["maxConcurrency"] != "16-32" || x["custom"] != 3 || x["hKeepAlivePeriod"] != 600 {
		t.Fatal(streams)
	}
	toConnections := XHTTP{Managed: true, Connections: "4"}
	if x := toConnections.Extra(streams)["xmux"].(map[string]any); x["maxConnections"] != "4" || x["maxConcurrency"] != nil {
		t.Fatal(x)
	}
	if prev["xmux"].(map[string]any)["maxConcurrency"] != "8" {
		t.Fatal("input mutation")
	}
	clean := XHTTP{Managed: true}.Extra(out)
	if clean["xPaddingBytes"] != nil || len(clean["xmux"].(map[string]any)) != 1 {
		t.Fatal(clean)
	}
}

func TestXMUXSerialization(t *testing.T) {
	// Existing hosts can contain zeroes written by earlier releases, other
	// selected limits or independent extension keys not owned by the editor.
	for _, input := range []string{
		`{"xmux":{"maxConnections":"4","maxConcurrency":"0","custom":3},"other":true}`,
		`{"xmux":{"maxConnections":0,"maxConcurrency":"16-32","custom":3},"other":true}`,
	} {
		var prev map[string]any
		if err := json.Unmarshal([]byte(input), &prev); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct{ connections, streams, omitted string }{
			{"4", "", "maxConcurrency"}, {"", "16-32", "maxConnections"}, {"", "", "maxConnections"},
		} {
			opt := XHTTP{Managed: true, Connections: tc.connections, Concurrency: tc.streams, KeepAlive: 30, Reuse: "64", Requests: "200-400", Lifetime: "900-1800", Padding: "100-1000"}
			out := opt.Extra(prev)
			encoded, err := json.Marshal(out)
			if err != nil {
				t.Fatal(err)
			}
			var actual map[string]any
			if err = json.Unmarshal(encoded, &actual); err != nil {
				t.Fatal(err)
			}
			xmux := actual["xmux"].(map[string]any)
			if _, ok := xmux[tc.omitted]; ok {
				t.Errorf("inactive %s present in %s", tc.omitted, encoded)
			}
			if _, ok := xmux["maxConcurrency"]; ok != (tc.streams != "") {
				t.Errorf("wrong concurrency in %s", encoded)
			}
			if xmux["custom"] != float64(3) || actual["other"] != true || xmux["hKeepAlivePeriod"] != float64(30) || xmux["cMaxReuseTimes"] != "64" || xmux["hMaxRequestTimes"] != "200-400" || xmux["hMaxReusableSecs"] != "900-1800" || actual["xPaddingBytes"] != "100-1000" {
				t.Errorf("lost data: %s", encoded)
			}
			again, _ := json.Marshal(opt.Extra(out))
			if string(again) != string(encoded) {
				t.Errorf("unstable extra: %s", again)
			}
		}
	}
}
