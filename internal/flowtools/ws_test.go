package flowtools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func wsFixture() dcCompileInput {
	f := simplePalette()
	n := f.Nodes["node-ru5"]
	n.Domain = "origin.example.org"
	f.Nodes[n.ID] = n
	f.Blocks[1].Data = map[string]any{
		"transport": "ws", "security": "tls", "protocol": "vless", "assigned_node_ids": []any{n.ID},
		"advanced":           map[string]any{"port": 8443},
		"transport_settings": map[string]any{"path": "/events", "host": n.Domain},
	}
	return f
}
func wsInbound(t *testing.T, f dcCompileInput) map[string]any {
	t.Helper()
	plan, ok, e := buildDirectCompilePlan(f)
	if !ok || e != nil || plan["status"] != "compiled" {
		t.Fatal(e, plan["issues"])
	}
	cfg := cloneMap(plan)["profiles"].([]any)[0].(map[string]any)["body"].(map[string]any)
	return cfg["inbounds"].([]any)[0].(map[string]any)
}

func TestWebSocketInbound(t *testing.T) {
	in := wsInbound(t, wsFixture())
	if p := entryPath(in); p != "/events" {
		t.Errorf("WebSocket path lost at publication: %s", p)
	}
	ss := cloneMap(in["streamSettings"])
	tls := cloneMap(ss["tlsSettings"])
	if ss["security"] != "tls" || ss["network"] != "ws" || ss["realitySettings"] != nil || len(sliceAny(tls["certificates"])) != 1 {
		t.Errorf("TLS not configured")
	}
	if err := checkSharedWS(in, cloneMap(in)); err != nil {
		t.Fatal(err)
	}
	wrong := cloneMap(in)
	stream, _ := wsStream(wrong)
	stream["tlsSettings"].(map[string]any)["certificates"] = []any{map[string]any{"certificateFile": "/other"}}
	if err := checkSharedWS(in, wrong); err == nil {
		t.Error("shared certificate mismatch accepted")
	}
	other := cloneMap(in)
	other["streamSettings"].(map[string]any)["wsSettings"].(map[string]any)["path"] = "/different"
	frag := map[string]any{"inbounds": []any{in}}
	if _, _, e := mergeSharedEntryConfig(map[string]any{"inbounds": []any{other}}, frag, "origin.example.org", "entry", 8443, ""); e == nil {
		t.Error("shared path silently reused")
	}
}

func TestWebSocketValidation(t *testing.T) {
	for _, path := range []string{"https://example.org/a", "//example.org/a", "/bad path", "/bad\r\nX:1", "/%0d%0a", "/../file", "/invalid#fragment"} {
		f := wsFixture()
		f.Blocks[1].Data["transport_settings"].(map[string]any)["path"] = path
		doc, ok, e := buildDirectCompilePlan(f)
		if e != nil || !ok || doc["status"] != "failed" {
			t.Errorf("invalid WS path accepted: %q", path)
		}
	}
}

func TestWebSocketRejectsAmbiguousSettings(t *testing.T) {
	for field, wrong := range map[string]any{
		"security":           "reality",
		"transport_settings": "/events",
		"tls":                map[string]any{"allowInsecure": true},
		"advanced":           map[string]any{"port": 8443.5},
	} {
		f := wsFixture()
		f.Blocks[1].Data[field] = wrong
		readPalette(t, f, "failed")
	}
}

func TestWebSocketRemna(t *testing.T) {
	var req map[string]any
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if e := json.NewDecoder(r.Body).Decode(&req); e != nil {
			t.Error(e)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("{\"response\":{\"uuid\":\"id\"}}"))
	}))
	defer mock.Close()
	rw := remnawaveClient{base: mock.URL, http: mock.Client()}
	rw.transport.Managed = true
	for _, hidden := range []bool{false, true} {
		_, e := rw.writeHost(t.Context(), "id", hostUpsertParams{IsHidden: hidden, Address: "web.example.org", SNI: "web.example.org", WSHost: "web.example.org", Path: "/events", Port: 443})
		if e != nil || req["path"] != "/events" || req["sni"] != "web.example.org" || req["host"] != req["sni"] || req["alpn"] != "http/1.1" || req["xhttpExtraParams"] != nil {
			t.Fatal(e, req)
		}
	}
}

func TestWebSocketExternalCompiler(t *testing.T) {
	f := wsFixture()
	f.Blocks = append(f.Blocks, dcBlock{ID: "external", Type: "external_ingress", Data: map[string]any{"cloudflare": true, "address": "web.example.org", "port": 443}})
	f.Edges[0].TargetBlockID = "external"
	f.Edges = append(f.Edges, dcEdge{ID: "to-entry", SourceBlockID: "external", TargetBlockID: "entry-1"})
	readPalette(t, f, "failed")
	f.Blocks[1].Data["transport_settings"] = map[string]any{"path": "/events"}
	doc := readPalette(t, f, "compiled")
	if !doc.Palette.ViaEntry || doc.Palette.Fronts["node-ru5"][0].Address != "web.example.org" || len(doc.Relays) != 0 {
		t.Fatal("external frontend should not need a relay")
	}
	in := wsInbound(t, f)
	ss, _ := wsStream(in)
	if wsSettings(ss).Host != "web.example.org" || !strings.EqualFold(stringVal(cloneMap(ss["tlsSettings"])["serverName"]), "origin.example.org") {
		t.Fatal("certificate and public identity mixed")
	}
}

func TestWSExternalReview(t *testing.T) {
	f := wsFixture()
	f.Blocks = append(f.Blocks, dcBlock{ID: "external", Type: "external_ingress", Data: map[string]any{"cloudflare": true, "address": "origin.example.org", "port": 443}})
	f.Edges[0].TargetBlockID = "external"
	f.Edges = append(f.Edges, dcEdge{ID: "connect", SourceBlockID: "external", TargetBlockID: "entry-1"})
	d, ok, e := buildDirectCompilePlan(f)
	if !ok || e != nil || d["status"] != "compiled" {
		t.Fatal(d["issues"], e)
	}
	rows := d["websocket_entries"].([]map[string]any)
	if len(rows) != 1 || rows[0]["cloudflare"] != true || rows[0]["port"] != 443 || rows[0]["origin_port"] != 8443 || rows[0]["path"] != "/events" {
		t.Fatal(rows)
	}
	f.Blocks[3].Data["port"] = 1234
	readPalette(t, f, "failed")
	f.Blocks[3].Data["port"] = 443
	f.Blocks[1].Data["transport"] = "xhttp"
	readPalette(t, f, "failed")
}
