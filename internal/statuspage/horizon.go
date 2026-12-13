package statuspage

import "strings"

// HorizonArtwork shares the public illustration, logo and typography with
// the subscription page without a dependency on an installed status site.
func HorizonArtwork() (script string, files map[string][]byte) {
	read := func(name string) []byte {
		b, err := assets.ReadFile("web/" + name)
		if err != nil {
			panic(err)
		}
		return b
	}
	files = make(map[string][]byte)
	for _, name := range []string{"mark.svg", "manrope-latin.woff2", "manrope-ru.woff2", "onest-latin.woff2", "onest-ru.woff2", "fonts.txt"} {
		files[name] = read(name)
	}
	script = strings.TrimSuffix(strings.TrimSpace(string(read("horizon.js"))), "mountain();")
	return
}
