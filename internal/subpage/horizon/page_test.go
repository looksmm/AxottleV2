package horizon

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/statuspage"
)

func TestSandboxedFranchisePreview(t *testing.T) {
	page, policy := FranchisePreview()
	_, afterData, ok := strings.Cut(page, `id="account-data">`)
	if !ok || !strings.Contains(afterData, `"Preview":true`) ||
		strings.Contains(page, "/assets/franchise/horizon.") || !strings.Contains(page, "<style>"+Styles+"</style>") {
		t.Fatal("preview requires an external asset or lacks the local sample")
	}
	_, body, ok := strings.Cut(afterData, "<script>")
	if !ok || strings.Count(page, "<script>") != 1 {
		t.Fatal("expected a single boot script following the sample")
	}
	script, _, ok := strings.Cut(body, "</script>")
	if !ok || script != strings.ReplaceAll(Script, "\r\n", "\n") {
		t.Fatal("inline script truncated")
	}
	hash := sha256.Sum256([]byte(script))
	if !strings.Contains(policy, "script-src 'sha256-"+base64.StdEncoding.EncodeToString(hash[:])+"';") ||
		!strings.Contains(policy, "frame-ancestors 'self'") || !strings.Contains(policy, "default-src 'none'") {
		t.Fatal("the preview must authorize only its bundled script")
	}
	live := FranchisePage(Subscriber{Brand: "Example"})
	if !strings.Contains(live, `src="/assets/franchise/horizon.js"`) || !strings.Contains(live, `href="/assets/franchise/horizon.css"`) {
		t.Fatal("public subscriber pages must retain their cacheable assets")
	}
}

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

func TestSubscriptionPreviewDocument(t *testing.T) {
	raw, policy := PreviewDocument()
	page := string(raw)
	_, after, ok := strings.Cut(page, "<script>")
	if !ok || strings.Count(page, "<script") != 1 || strings.Contains(page, "@@SAMPLE@@") || strings.Contains(page, "data-panel=") {
		t.Fatal("expected a single static script and no subscriber data")
	}
	script, _, ok := strings.Cut(after, "</script>")
	if !ok || !strings.Contains(script, "axottle:subscription-preview") || !strings.Contains(script, "example.invalid/preview") {
		t.Fatal("missing sandboxed preview client")
	}
	hash := sha256.Sum256([]byte(script))
	for _, rule := range []string{"script-src 'sha256-" + base64.StdEncoding.EncodeToString(hash[:]) + "';", "sandbox allow-scripts;", "default-src 'none'", "frame-ancestors 'self'", "form-action 'none'"} {
		if !strings.Contains(policy, rule) {
			t.Fatalf("missing preview policy %s", rule)
		}
	}
}

func TestSharedHorizonStyles(t *testing.T) {
	_, art := statuspage.HorizonArtwork()
	// Normalize font paths that differ between the public build and srcdoc.
	font := regexp.MustCompile(`url\([^)]*\) format\('woff2'\)`)
	norm := func(css string) string { return font.ReplaceAllString(css, "FONT") }
	for _, preview := range []pageMode{deployment, legacyPreview, editorPreview} {
		files, _ := build(preview)
		doc := string(files["index.html"])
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
