package franchise

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBrandFont(t *testing.T) {
	for _, name := range []string{"", "rubik", "unbounded", "lobster"} {
		b := Business{BrandFont: name, BrandMark: "H"}
		if err := b.valid(); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(b)
		var got Business
		if err != nil || json.Unmarshal(raw, &got) != nil || got.BrandFont != name || (name == "" && strings.Contains(string(raw), "BrandFont")) {
			t.Fatal(string(raw))
		}
	}
	if (Business{BrandFont: "Arial"}).valid() == nil {
		t.Fatal("unrecognized font")
	}
	if strings.Count(brandFaces, "url(data:font/woff2;base64,") != 12 || strings.Contains(brandFaces, "./files") || !strings.Contains(generatorFonts, brandFaces) || !strings.Contains(artHTML, "typography.css?v=117") {
		t.Fatal("incomplete or external font pack")
	}
}
