package horizon

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"strings"
	"sync"

	"github.com/looksmm/AxottleV2-web/components/new/franchise-art"
	"github.com/looksmm/AxottleV2/internal/statuspage"
)

// Run the editor's renderer as an ES module. Keep artwork independent of the
// account script so a failed canvas cannot prevent a subscriber from logging in.
var Landscape = string(franchiseart.Renderer) + "\n" + read("landscape.js")

const LandscapeTag = `<script type="module" src="/assets/franchise/landscape.js?v=1"></script>`
const accountTag = `<script defer src="/assets/franchise/horizon.js?v=2"></script>`
const styleTag = `<link rel="stylesheet" href="/assets/franchise/horizon.css?v=2">`
const FranchiseTags = styleTag + accountTag + LandscapeTag

var shell, Styles, Script, Mark = franchiseAssets()

func franchiseAssets() (string, string, string, string) {
	_, art := statuspage.HorizonArtwork()
	css := string(art["horizon.css"]) + "\n" + read("account.css") + "\n" + read("franchise.css")
	for name, font := range art {
		if strings.HasSuffix(name, ".woff2") {
			css = strings.ReplaceAll(css, "./"+name, dataURL("font/woff2", font))
		}
	}
	mark := dataURL("image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect width="32" height="32" rx="10" fill="#204766"/><path d="M5 22l8-13 5 7 3-4 6 10" fill="white"/></svg>`))
	shell := strings.NewReplacer(`<meta name="referrer" content="no-referrer">`, "", "@@MARK@@", mark, "<style>@@CSS@@</style>", styleTag,
		"@@BOOT@@", accountTag+LandscapeTag,
		"<script>@@SKY@@</script>", "", "<%= metaDescription %>", "Моя подписка").Replace(read("index.html"))
	js := "(()=>{\n" + read("widgets.bundle.js") + "\n" + read("colors.js") + "\n" + read("account.js") + "\n" + read("franchise.js") + "\n})();\n" + read("notices.txt")
	return shell, css, js, mark
}

type Subscriber struct {
	ArtVariation                                                                        int
	Favicon                                                                             string
	Cabinet                                                                             bool
	Brand, Logo, Support, Title, Accent, Theme, Bot, Status, Expiry, Limit, Used, Proof string
	LimitBytes, UsedBytes                                                               int64
	Devices                                                                             int
	Preview                                                                             bool
}

func FranchisePage(v Subscriber) string {
	page := shell
	if strings.HasPrefix(v.Favicon, "/favicon.ico?v=") || strings.HasPrefix(v.Favicon, "https://") {
		page = strings.Replace(page, `rel="icon" href="`+Mark+`"`, `rel="icon" href="`+html.EscapeString(v.Favicon)+`"`, 1)
	}
	// json.Marshal escapes HTML delimiters even for administrator-provided text.
	data, _ := json.Marshal(v)
	return strings.NewReplacer("<%= metaTitle %>", html.EscapeString(v.Brand), "@@DATA@@", `<script type="application/json" id="account-data">`+string(data)+"</script>").Replace(page)
}

// The sandboxed preview has an opaque origin. WebKit rejects even local
// 'self' subresources there. Keep the iframe isolated and authorize only
// the bundled script. Account pages still use their cacheable asset URLs.
var FranchisePreview = sync.OnceValues(func() (string, string) {
	script := strings.ReplaceAll(Script+"\n"+Landscape, "\r\n", "\n")
	sum := sha256.Sum256([]byte(script))
	policy := "default-src 'none'; script-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) +
		"'; style-src 'unsafe-inline'; img-src data: https:; font-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
	// Execute after the fixed sample data instead of deferring an inline script.
	page := strings.NewReplacer(
		styleTag, "<style>"+Styles+"</style>",
		accountTag+LandscapeTag, "",
		"</body>", `<script type="module">`+script+"</script></body>",
	).Replace(FranchisePage(Subscriber{Preview: true}))
	return page, policy
})

func FontLicenses() string { _, a := statuspage.HorizonArtwork(); return string(a["fonts.txt"]) }

// CabinetAssets reuses the locally bundled import helpers and licensed fonts.
// No subscription URL is sent to an external QR or link generation service.
func CabinetAssets() (string, string) {
	var fonts strings.Builder
	for _, part := range strings.Split(Styles, "@font-face")[1:] {
		if text, _, ok := strings.Cut(part, "}"); ok {
			fonts.WriteString("@font-face" + text + "}\n")
		}
	}
	return fonts.String(), read("widgets.bundle.js") + "\n" + read("notices.txt") + "\n"
}
