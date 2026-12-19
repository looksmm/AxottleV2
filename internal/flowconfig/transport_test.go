package flowconfig

import "testing"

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
	if out["path"] != "/keep" || m["custom"] != 3 || m["maxConcurrency"] != "0" || m["maxConnections"] != "2-6" || m["hKeepAlivePeriod"] != 600 {
		t.Fatal(out)
	}
	toStreams := XHTTP{Managed: true, Concurrency: "16-32", KeepAlive: 600}
	streams := toStreams.Extra(out)
	if x := streams["xmux"].(map[string]any); x["maxConnections"] != "0" || x["maxConcurrency"] != "16-32" || x["custom"] != 3 || x["hKeepAlivePeriod"] != 600 {
		t.Fatal(streams)
	}
	toConnections := XHTTP{Managed: true, Connections: "4"}
	if x := toConnections.Extra(streams)["xmux"].(map[string]any); x["maxConnections"] != "4" || x["maxConcurrency"] != "0" {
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
