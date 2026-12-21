// Package adminui binds the Core's custom elements to the same Tailwind
// classes as the React controls. The public status site has its own theme.
package adminui

import (
	"bytes"
	_ "embed"
	"encoding/json"

	buttontheme "github.com/looksmm/AxottleV2-web/components/new/button-theme"
	editorhost "github.com/looksmm/AxottleV2-web/components/new/editor-host"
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
func Editor(source []byte, styles ...[]byte) []byte {
	layers := append([][]byte{Fields, stylesheet}, styles...)
	css, _ := json.Marshal(string(bytes.Join(layers, []byte("\n"))))
	return bytes.Join([][]byte{
		[]byte("(() => {\n'use strict';\nconst theme = "), buttontheme.JSON,
		[]byte(";\nconst panelStyle = "), css, []byte(";\n"), controls, source, []byte("\n})();"),
	}, nil)
}

// Route loads the same source host for the standalone export. Keep the module
// private so successive Next navigations cannot collide or share state.
func Route(editor, adapter []byte) []byte {
	return bytes.Join([][]byte{editor, []byte("\n;((module)=>{"), editorhost.Source, []byte("\n"), adapter, []byte("\n})({exports:{}});")}, nil)
}
