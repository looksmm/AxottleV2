// Package horizon builds a complete frontend for Remnawave Subscription Page.
// The server compiles index.html with EJS. No changes to its entrypoint,
// middleware, subscription handlers, or proxy are required.
package horizon

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/looksmm/axottle/internal/statuspage"
)

//go:embed web/*.css web/*.html web/account.js web/start.js web/public.js web/preview.js web/widgets.bundle.js web/notices.txt
var files embed.FS

func read(name string) string {
	raw, err := files.ReadFile("web/" + name)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func dataURL(mime string, v []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(v)
}

func build(preview bool) map[string][]byte {
	out := map[string][]byte{}
	asset := func(name string, v []byte) string {
		ext := path.Ext(name)
		key := fmt.Sprintf("assets/%s-%x%s", strings.TrimSuffix(name, ext), sha256.Sum256(v), ext)
		out[key] = v
		return "/" + key
	}
	sky, art := statuspage.HorizonArtwork()
	var fonts strings.Builder
	for _, family := range []string{"Manrope", "Onest"} {
		for _, lang := range []string{"latin", "ru"} {
			name := strings.ToLower(family) + "-" + lang + ".woff2"
			src := dataURL("font/woff2", art[name])
			if !preview {
				src = asset(name, art[name])
			}
			chars := "U+0000-00FF,U+2000-206F,U+20AC,U+2190-21FF"
			if lang == "ru" {
				chars = "U+0400-052F,U+2116"
			}
			fmt.Fprintf(&fonts, "@font-face{font-family:'Horizon %s';src:url(%s) format('woff2');font-weight:400 800;font-display:swap;unicode-range:%s}\n", family, src, chars)
		}
	}
	common := "(()=>{\n'use strict';\n" + read("widgets.bundle.js") + "\n" + read("account.js") + "\n"
	var boot, data string
	if preview {
		boot = ""
		data = `<script type="application/json" id="sample">@@SAMPLE@@</script><script>` + common + read("preview.js") + "\n})();</script>"
	} else {
		js := common + read("public.js") + "\n})();\n" + read("notices.txt")
		src := asset("horizon.js", []byte(js))
		boot = `<script>` + read("start.js") + `</script><script defer src="` + src + `"></script>`
		data = `<div id="subscription" hidden data-panel="<%= panelData %>"></div>`
		out["assets/fonts.txt"] = art["fonts.txt"]
	}
	tpl := strings.NewReplacer("@@MARK@@", dataURL("image/svg+xml", art["mark.svg"]),
		"@@CSS@@", fonts.String()+read("account.css"), "@@BOOT@@", boot, "@@DATA@@", data,
		"@@SKY@@", "(()=>{\n"+sky+"\ntry {mountain()} catch { /* CSS gradient remains */ }\n})();").Replace(read("index.html"))
	if preview {
		tpl = strings.NewReplacer("<%= metaTitle %>", "Горизонт", "<%= metaDescription %>", "Предпросмотр").Replace(tpl)
	}
	out["index.html"] = []byte(tpl)
	return out
}

func Preview() []byte { return build(true)["index.html"] }

// Archive has a stable byte representation so the release manifest can sign
// exactly what an operator extracts into /opt/app/frontend.
func Archive(w io.Writer) error {
	out := build(false)
	gz := gzip.NewWriter(w)
	t := tar.NewWriter(gz)
	for _, k := range slices.Sorted(maps.Keys(out)) {
		data := out[k]
		if err := t.WriteHeader(&tar.Header{Name: k, Mode: 0644, Size: int64(len(data))}); err != nil {
			return err
		}
		if _, err := t.Write(data); err != nil {
			return err
		}
	}
	if err := t.Close(); err != nil {
		return err
	}
	return gz.Close()
}
