package flowtools

import (
	"crypto/sha256"
	"fmt"
	"slices"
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
	if file.Host != "origin.example.org" || file.Port != 443 || !slices.Equal(file.Paths, []string{"/events", "/other"}) || !strings.Contains(file.Script, `HOST, PORT, PATHS = "origin.example.org", 443, ["/events","/other"]`) ||
		file.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(file.Script))) || !strings.Contains(file.Script, "access_log off;") || !strings.Contains(file.Script, "error_log memory:16k emerg;") {
		t.Fatal("wrong authority, paths, logging profile or digest")
	}
	for _, s := range []string{"access_log /var/log", "nginx.conf", "LOG.open", "Axottle-log-check-", "/etc/letsencrypt/"} {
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
		doc := map[string]any{"status": tc.status, "websocket_entries": []map[string]any{{"address": tc.host, "port": tc.port, "external": tc.external, "path": "/events"}}}
		if len(nginxLogInstallers(doc)) != 0 {
			t.Errorf("unexpected installer for %+v", tc)
		}
	}
}

func TestLogInstallerGroupsByListener(t *testing.T) {
	row := func(port int, path string) map[string]any {
		return map[string]any{"address": "edge.example.org", "port": port, "path": path, "external": true}
	}
	entries := []map[string]any{row(443, "/b"), row(443, "/a"), row(443, "/b"), row(8443, "/c")}
	d := map[string]any{"status": "compiled", "websocket_entries": entries}
	files := nginxLogInstallers(d)
	if len(files) != 2 || !slices.Equal(files[0].Paths, []string{"/a", "/b"}) || !slices.Equal(files[1].Paths, []string{"/c"}) {
		t.Fatal("listener groups are not isolated")
	}
	entries[0], entries[1] = entries[1], entries[0]
	if nginxLogInstallers(d)[0].SHA256 != files[0].SHA256 {
		t.Fatal("unstable installer")
	}
	for _, bad := range []string{"", "/", "//x", "/a/../b", "/a?debug", "/foo\\nbar", "/x\\\";exit", "/a%0ab", "/a{b}", "/$request_uri", "/x#test"} {
		d["websocket_entries"] = append(entries, row(443, bad))
		got := nginxLogInstallers(d)
		if len(got) != 1 || got[0].Port != 8443 {
			t.Fatalf("invalid path accepted or unrelated listener affected: %q", bad)
		}
	}
}
