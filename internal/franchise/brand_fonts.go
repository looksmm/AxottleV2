package franchise

import (
	"embed"
	"encoding/base64"
	"strings"
)

//go:embed brandfonts/*
var brandAssets embed.FS

// Keep the generator self-contained. The customer cabinet and the dashboard
// do not need to download the extra weights.
var brandFaces, brandLicenses = func() (string, string) {
	read := func(name string) []byte {
		b, err := brandAssets.ReadFile("brandfonts/" + name)
		if err != nil {
			panic(err)
		}
		return b
	}
	css := string(read("faces.css"))
	var licenses strings.Builder
	for _, family := range []string{"rubik", "unbounded", "lobster"} {
		licenses.WriteString("\n\n" + family + "\n")
		licenses.Write(read(family + "-LICENSE.txt"))
		weight := "900"
		if family == "lobster" {
			weight = "400"
		}
		for _, subset := range []string{"latin", "latin-ext", "cyrillic", "cyrillic-ext"} {
			file := family + "-" + subset + "-" + weight + "-normal.woff2"
			css = strings.ReplaceAll(css, "url("+file+")", "url(data:font/woff2;base64,"+base64.StdEncoding.EncodeToString(read(file))+")")
		}
	}
	return css, licenses.String()
}()
