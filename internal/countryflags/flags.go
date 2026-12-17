// Package countryflags shares the panel's self-contained 4:3 SVGs with Horizon.
package countryflags

import (
	_ "embed"
	"encoding/json"
)

// Catalog is also embedded in the status scripts. The public domain does
// not serve the admin /assets/flags/ route.
//
//go:embed flags.json
var Catalog string

var flags map[string]string

func init() {
	if err := json.Unmarshal([]byte(Catalog), &flags); err != nil {
		panic(err)
	}
}

func Lookup(code string) (string, bool) {
	svg, ok := flags[code]
	return svg, ok
}
