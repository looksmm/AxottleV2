package franchise

import (
	_ "embed"
	"github.com/looksmm/AxottleV2/internal/subpage/horizon"
	"html"
	"strings"
)

//go:embed art.js
var artJS string

//go:embed art.css
var artCSS string

//go:embed art.html
var artHTML string

//go:embed cabinet.js
var cabinetJS string

//go:embed cabinet.css
var cabinetCSS string

//go:embed cabinet_icons.svg
var cabinetIcons string

var ownerStyles, ownerScript, generatorStyles, generatorFonts = func() (string, string, string, string) {
	fonts, script := horizon.CabinetAssets()
	return fonts + cabinetCSS, "(()=>{\n" + script + "\n" + cabinetJS + "\n})();\n", artCSS, fonts + brandFaces
}()

func cabinetPage(o owner) string {
	c := o.Live
	b := c.Business
	color := b.Accent
	if color == "" {
		color = map[string]string{"orbit": "#6750c6", "forma": "#ad461d", "north": "#087569"}[b.Theme]
	}
	if !colorRE.MatchString(color) {
		color = "#2267de"
	}
	title := b.PageTitle
	if title == "" {
		title = "Моя подписка"
	}
	mark := b.BrandMark
	if mark == "" {
		mark = strings.ToUpper(string([]rune(c.Name + " ")[0]))
	}
	favicon := horizon.Mark
	logo := `<i id="mark">` + html.EscapeString(mark) + `</i>`
	if goodURL(c.Logo) {
		logo = `<img alt="" src="` + html.EscapeString(siteLogo(c)) + `">`
	}
	if href := iconHref(c.Favicon, c.Logo); href != "" {
		favicon = html.EscapeString(href)
	}
	return `<!doctype html><html lang="ru"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex,nofollow"><meta name="referrer" content="no-referrer"><link rel="icon" href="` + favicon + `"><link rel="stylesheet" href="/assets/franchise/cabinet.css?v=190"><title>` + html.EscapeString(c.Name+" · "+title) + `</title><script defer src="/assets/franchise/cabinet.js?v=196"></script></head><body style="--blue:` + color + `" data-access="` + html.EscapeString(o.Access) + `" data-title="` + html.EscapeString(title) + `" data-bot="` + html.EscapeString(o.Username) + `" data-support="` + html.EscapeString(c.Support) + `">` + cabinetIcons + `<main><div class="panorama"><canvas id="sky"></canvas></div><div class="wrap"><header><strong>` + logo + `<span>` + html.EscapeString(c.Name) + `</span></strong><div id="actions"></div></header><div id="view" aria-live="polite"><div class="hero"><h1>` + html.EscapeString(title) + `</h1><p>Загружаем кабинет…</p></div></div></div></main><dialog id="pop"></dialog><div class="notice" role="status" hidden></div></body></html>`
}
