package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfflineXrayCopy(t *testing.T) {
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	in, out := path("private-source"), path("private-output")
	raw := []byte(`{"outbounds":[{"protocol":"vless","tag":"AXO_LAB_D_","settings":{"vnext":[{"address":"entry.example.org","port":9443,
	"users":[{"id":"00000000-0000-c350-8000-000000000001","encryption":"none"}]}]},
	"streamSettings":{"network":"raw","security":"tls","tlsSettings":{"serverName":"entry.example.org"}}}]}`)
	if err := os.WriteFile(in, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if n, err := copySubscription(in, out); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	flat, err := os.ReadFile(out)
	if err != nil || bytes.Contains(flat, []byte("vnext")) || !bytes.Contains(flat, []byte("entry.example.org")) {
		t.Fatal("missing conversion")
	}
	if st, err := os.Stat(out); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("unsafe output")
	}
	if err := os.Symlink(in, path("link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path("missing"), path("dangling")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path("bad"), []byte(`{"value":"private"`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{in, in}, {in, out}, {in, path("link")}, {in, path("dangling")}, {path("link"), path("other")}, {path("bad"), path("other")}, {dir, path("other")}} {
		if n, err := copySubscription(pair[0], pair[1]); n != 0 || err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("unsafe copy or public error")
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 5 {
		t.Fatal("partial output or leaked temporary file")
	}
	for name, want := range map[string][]byte{in: raw, out: flat} {
		if data, err := os.ReadFile(name); err != nil || !bytes.Equal(data, want) {
			t.Fatal("existing file changed")
		}
	}
}
