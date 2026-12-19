package flowtools

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

func TestLogInstallerBoundToExternalAuthority(t *testing.T) {
	f := wsFixture()
	f.Blocks = append(f.Blocks, dcBlock{ID: "external", Type: "external_ingress", Data: map[string]any{"address": "origin.example.org", "port": 443}})
	f.Edges[0].TargetBlockID = "external"
	f.Edges = append(f.Edges, dcEdge{ID: "connect", SourceBlockID: "external", TargetBlockID: "entry-1"})
	d, ok, err := buildDirectCompilePlan(f)
	if !ok || err != nil || d["status"] != "compiled" {
		t.Fatal(d["issues"], err)
	}
	rows := d["websocket_entries"].([]map[string]any)
	d["websocket_entries"] = append(rows, map[string]any{"address": "ORIGIN.EXAMPLE.ORG", "port": 443, "external": true, "path": "/other"})
	files := nginxLogInstallers(d)
	if len(files) != 1 || d["nginx_log_installers"] != nil {
		t.Fatal("expected a single response-only installer on the reviewed plan")
	}
	file := files[0]
	if file.Host != "origin.example.org" || file.Port != 443 || !strings.Contains(file.Script, `HOST, PORT = "origin.example.org", 443`) ||
		file.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(file.Script))) || !strings.Contains(file.Script, "buffer=4k flush=1s;") {
		t.Fatal("wrong authority, logging profile or digest")
	}
	for _, s := range []string{"access_log off", "error_log off", "/events", "/other", "proxy_pass", "/etc/letsencrypt/"} {
		if strings.Contains(file.Script, s) {
			t.Fatalf("unexpected installer text: %s", s)
		}
	}
}

func TestLogInstallersSkipInvalidAndInternalSites(t *testing.T) {
	for _, tc := range []struct {
		host, status string
		port         int
		external     bool
	}{
		{"site.example.org", "failed", 443, true}, {"site.example.org", "compiled", 443, false},
		{"site.example.org", "compiled", 65536, true}, {"site.example.org", "compiled", 0, true},
		{"127.0.0.1", "compiled", 443, true}, {"example.org\"\nprint(0)", "compiled", 443, true},
	} {
		doc := map[string]any{"status": tc.status, "websocket_entries": []map[string]any{{"address": tc.host, "port": tc.port, "external": tc.external}}}
		if len(nginxLogInstallers(doc)) != 0 {
			t.Errorf("unexpected installer for %+v", tc)
		}
	}
}
