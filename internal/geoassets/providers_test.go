package geoassets

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestClientsFiles(t *testing.T) {
	dir := os.Getenv("TEST_GEO_RELEASE")
	if dir == "" {
		t.Skip("requires a local verified release")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "rel.json"))
	var m manifest
	if err != nil || json.Unmarshal(raw, &m) != nil {
		t.Fatal("release fixture")
	}
	for i, x := range []struct {
		name   string
		groups map[string]bool
	}{{"geosite.dat", map[string]bool{"private": false, "category-ru": false, "ru-available-only-inside": false}}, {"geoip.dat", map[string]bool{"private": false, "ru": false}}} {
		f, err := m.file(x.name)
		if err != nil {
			t.Fatal(err)
		}
		file, err := os.Open(filepath.Join(dir, f.Name))
		if err != nil {
			t.Fatal(err)
		}
		data := matchers{}
		err = data.expand(file, f, x.groups, i == 0)
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		for k, list := range data {
			t.Log(k, len(list))
			if k == "domain_regex" {
				t.Log(list[:min(5, len(list))])
			}
		}
	}
}
func TestClientsDat(t *testing.T) {
	// One GeoSite with suffix "abc", one GeoIP 1.2.3.0/24.
	for i, b := range [][]byte{{10, 13, 10, 2, 82, 85, 18, 7, 8, 2, 18, 3, 97, 98, 99}, {10, 14, 10, 2, 82, 85, 18, 8, 10, 4, 1, 2, 3, 0, 16, 24}} {
		file := File{Size: int64(len(b)), SHA256: fmt.Sprintf("%x", sha256.Sum256(b))}
		m := matchers{}
		if err := m.expand(bytes.NewReader(b), file, map[string]bool{"ru": false}, i == 0); err != nil {
			t.Fatal(err)
		}
		if i == 0 && m["domain_suffix"][0] != "abc" || i == 1 && m["ip_cidr"][0] != "1.2.3.0/24" {
			t.Fatal(m)
		}
		file.SHA256 = "invalid"
		if err := m.expand(bytes.NewReader(b), file, map[string]bool{"ru": false}, i == 0); err == nil {
			t.Fatal("wrong checksum")
		}
	}
}
