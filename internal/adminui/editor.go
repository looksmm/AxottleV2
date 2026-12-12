// Package adminui binds the Core's custom elements to the same Tailwind
// classes as the React controls. The public status site has its own theme.
package adminui

import (
	"bytes"
	_ "embed"
	"encoding/json"

	buttontheme "github.com/looksmm/axottle/web/admin/components/new/button-theme"
)

// Fields styles the native selects and checkboxes shared with Flow.
//
//go:embed fields.css
var Fields []byte

//go:embed editor.css
var stylesheet []byte

//go:embed editor.js
var controls []byte

// Editor scopes the helpers to the route chunk. Both routes can be loaded
// during one Next.js session, in either order.
func Editor(source []byte) []byte {
	css, _ := json.Marshal(string(Fields) + string(stylesheet))
	return bytes.Join([][]byte{
		[]byte("(() => {\n'use strict';\nconst theme = "), buttontheme.JSON,
		[]byte(";\nconst panelStyle = "), css, []byte(";\n"), controls, source, []byte("\n})();"),
	}, nil)
}
