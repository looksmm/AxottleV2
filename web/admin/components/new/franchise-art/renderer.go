// Package franchiseart serves the same renderer to the standalone exporter and panel.
package franchiseart

import _ "embed"

//go:embed renderer.js
var Renderer []byte
