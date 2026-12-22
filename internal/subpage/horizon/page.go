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

	"github.com/looksmm/AxottleV2/internal/statuspage"
)

//go:embed web/*.css web/*.html web/colors.js web/account.js web/franchise.js web/landscape.js web/start.js web/public.js web/preview.js web/widgets.bundle.js web/notices.txt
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

type pageMode int

const (
	deployment pageMode = iota
	legacyPreview
	editorPreview
)

func build(mode pageMode) (map[string][]byte, string) {
	preview := mode != deployment
	out := map[string][]byte{}
	asset := func(name string, v []byte) string {
		ext := path.Ext(name)
		key := fmt.Sprintf("assets/%s-%x%s", strings.TrimSuffix(name, ext), sha256.Sum256(v), ext)
		out[key] = v
		return "/" + key
	}
	sky, art := statuspage.HorizonArtwork()
	// Only the paths differ. Remnawave serves assets by digest while
	// the sandboxed preview has no access to the subscription domain.
	styles := string(art["horizon.css"])
	for name, font := range art {
		if !strings.HasSuffix(name, ".woff2") {
			continue
		}
		var src string
		if preview {
			src = dataURL("font/woff2", font)
		} else {
			src = asset(name, font)
		}
		styles = strings.ReplaceAll(styles, "./"+name, src)
	}
	common := "(()=>{\n'use strict';\n" + read("widgets.bundle.js") + "\n" + read("colors.js") + "\n" + read("account.js") + "\n"
	var boot, data, policy string
	scenery := "(()=>{\n" + sky + "\ntry {mountain()} catch { /* CSS gradient remains */ }\n})();"
	template := read("index.html")
	if preview {
		script := common + read("preview.js") + "\n})();"
		if mode == editorPreview {
			// Authorize one immutable bundle in the isolated frame. Neither the
			// document nor its policy depends on any of the operator's inputs.
			template = strings.Replace(template, "<script>@@SKY@@</script>", "", 1)
			script = strings.ReplaceAll(scenery+"\n"+script, "\r\n", "\n")
			digest := sha256.Sum256([]byte(script))
			policy = "sandbox allow-scripts; default-src 'none'; script-src 'sha256-" + base64.StdEncoding.EncodeToString(digest[:]) +
				"'; style-src 'unsafe-inline'; img-src data: https:; font-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
		} else {
			data = `<script type="application/json" id="sample">@@SAMPLE@@</script>`
		}
		data += "<script>" + script + "</script>"
	} else {
		js := common + read("public.js") + "\n})();\n" + read("notices.txt")
		src := asset("horizon.js", []byte(js))
		boot = `<script>` + read("start.js") + `</script><script defer src="` + src + `"></script>`
		data = `<div id="subscription" hidden data-panel="<%= panelData %>"></div>`
		out["assets/fonts.txt"] = art["fonts.txt"]
	}
	tpl := strings.NewReplacer("@@MARK@@", dataURL("image/svg+xml", art["mark.svg"]),
		"@@CSS@@", styles+"\n"+read("account.css"), "@@BOOT@@", boot, "@@DATA@@", data,
		"@@SKY@@", scenery).Replace(template)
	if preview {
		tpl = strings.NewReplacer("<%= metaTitle %>", "Горизонт", "<%= metaDescription %>", "Предпросмотр").Replace(tpl)
	}
	out["index.html"] = []byte(tpl)
	return out, policy
}

func Preview() []byte {
	files, _ := build(legacyPreview)
	return files["index.html"]
}

func PreviewDocument() ([]byte, string) {
	files, policy := build(editorPreview)
	return files["index.html"], policy
}

// Archive has a stable byte representation so the release manifest can sign
// exactly what an operator extracts into /opt/app/frontend.
func Archive(w io.Writer) error {
	out, _ := build(deployment)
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
