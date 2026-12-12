package flowconfig

import (
	"encoding/json"
	"testing"
)

func TestServerXHTTPPing(t *testing.T) {
	for _, extra := range []bool{false, true} {
		x := map[string]any{"mode": "packet-up", "path": "/original", "host": "front.example"}
		settings := x
		if extra {
			settings = map[string]any{}
			x["extra"] = settings
		}
		settings["h2Params"] = map[string]any{"MaxConcurrentStreams": 300}
		in := map[string]any{"streamSettings": map[string]any{"network": "xhttp", "xhttpSettings": x}}
		original, _ := json.Marshal(in)
		ConfigureXHTTPPing(in, false)
		first, _ := json.Marshal(in)
		ConfigureXHTTPPing(in, false)
		second, _ := json.Marshal(in)
		h2 := settings["h2Params"].(map[string]any)
		if string(first) != string(second) || h2["SendPingTimeout"] != int64(60000000000) || h2["PingTimeout"] != int64(30000000000) || h2["MaxConcurrentStreams"] != 300 {
			t.Fatal(string(second))
		}
		ConfigureXHTTPPing(in, true)
		restored, _ := json.Marshal(in)
		if string(restored) != string(original) {
			t.Fatalf("unrelated field changed: %s", restored)
		}
	}
	for _, net := range []string{"raw", "grpc", "ws", "tcp", "httpupgrade", ""} {
		in := map[string]any{"streamSettings": map[string]any{"network": net}}
		original, _ := json.Marshal(in)
		ConfigureXHTTPPing(in, false)
		got, _ := json.Marshal(in)
		if string(original) != string(got) {
			t.Fatal(net)
		}
	}
}
