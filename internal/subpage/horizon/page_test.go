package horizon

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/statuspage"
)

func TestFrontendArchive(t *testing.T) {
	var a, b bytes.Buffer
	if err := Archive(&a); err != nil {
		t.Fatal(err)
	}
	if err := Archive(&b); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("unstable build")
	}
	z, err := gzip.NewReader(&a)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	r := tar.NewReader(z)
	contents := map[string]string{}
	for {
		head, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		if head.Typeflag != tar.TypeReg || head.Mode != 0644 || strings.Contains(head.Name, "..") || (head.Name != "index.html" && !strings.HasPrefix(head.Name, "assets/")) {
			t.Fatal(head.Name)
		}
		contents[head.Name] = string(raw)
	}
	doc := contents["index.html"]
	for _, token := range []string{"<%= panelData %>", "<%= metaTitle %>", "<%= metaDescription %>", `<main id="horizon"`, "<h1>Моя подписка</h1>", "/assets/.app-config-v2.json", `<script defer src="/assets/horizon-`} {
		if strings.Count(doc, token) != 1 {
			t.Errorf("%q must occur once", token)
		}
	}
	if strings.Count(doc, "<%") != 3 {
		t.Fatal("unexpected template code")
	}
	matches := regexp.MustCompile(`/(assets/[\w.-]+\.(js|woff2))\b`).FindAllStringSubmatch(doc, -1)
	if len(matches) != 5 {
		t.Fatal("missing font or application asset")
	}
	for _, m := range matches {
		if len(contents[m[1]]) == 0 {
			t.Error(m[1])
		}
	}
	for name, data := range contents {
		for _, token := range []string{`id="root"`, "subscription-theme/", "original.hidden", "attachShadow(", "@@", "example.invalid/preview", "ui.hidenet", "axottle-assets/"} {
			if strings.Contains(data, token) && !strings.HasSuffix(name, "woff2") {
				t.Errorf("%s unexpectedly includes %s", name, token)
			}
		}
	}
}
func TestPreviewUsesNoLiveCredentials(t *testing.T) {
	doc := string(Preview())
	for _, token := range []string{"@@SAMPLE@@", "example.invalid/preview", "<h1>Моя подписка</h1>"} {
		if !strings.Contains(doc, token) {
			t.Fatal(token)
		}
	}
	for _, token := range []string{"<%", "/assets/.app-config", "data-panel=", `src="/assets/`} {
		if strings.Contains(doc, token) {
			t.Fatal(token)
		}
	}
}

func TestSharedHorizonStyles(t *testing.T) {
	_, art := statuspage.HorizonArtwork()
	// Normalize font paths that differ between the public build and srcdoc.
	font := regexp.MustCompile(`url\([^)]*\) format\('woff2'\)`)
	norm := func(css string) string { return font.ReplaceAllString(css, "FONT") }
	for _, preview := range []bool{false, true} {
		doc := string(build(preview)["index.html"])
		_, css, ok := strings.Cut(doc, "<style>")
		if !ok || !strings.HasPrefix(norm(css), norm(string(art["horizon.css"]))) {
			t.Errorf("preview %v does not use Horizon styles", preview)
		}
		for _, marker := range []string{`class="brand"`, `class="cloudHero"`, `class="sign stale"`, `class="summary cloudCard"`, `class="connect cloudCard"`} {
			if !strings.Contains(doc, marker) {
				t.Errorf("missing %s", marker)
			}
		}
	}
}
