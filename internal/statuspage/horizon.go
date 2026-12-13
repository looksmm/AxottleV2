package statuspage

import (
	"bytes"
	"strings"
)

func horizonFile(name string) []byte {
	b, err := assets.ReadFile("web/" + name)
	if err != nil {
		panic(err)
	}
	return b
}

// Keep the existing public stylesheet URL for reverse proxies with an explicit
// list of permitted assets. Both the public page and the preview use this CSS.
var statusStyles = bytes.Join([][]byte{horizonFile("horizon.css"), horizonFile("style.css")}, []byte("\n"))

// HorizonArtwork shares the public layout, illustration, logo and typography with
// the subscription page without a dependency on an installed status site.
func HorizonArtwork() (script string, files map[string][]byte) {
	files = make(map[string][]byte)
	for _, name := range []string{"horizon.css", "mark.svg", "manrope-latin.woff2", "manrope-ru.woff2", "onest-latin.woff2", "onest-ru.woff2", "fonts.txt"} {
		files[name] = horizonFile(name)
	}
	script = strings.TrimSuffix(strings.TrimSpace(string(horizonFile("horizon.js"))), "mountain();")
	return
}
