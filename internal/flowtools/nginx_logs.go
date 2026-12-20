package flowtools

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/looksmm/AxottleV2/internal/flowconfig"
)

//go:embed nginx_logs.py
var nginxLogScript string

type logInstaller struct {
	Host   string   `json:"host"`
	Port   int      `json:"port"`
	Paths  []string `json:"paths"`
	Script string   `json:"script"`
	SHA256 string   `json:"sha256"`
}

var literalWebPath = regexp.MustCompile(`^/[A-Za-z0-9._~/-]+$`)

// Group by the public listener, never by an origin or by node. Only accept
// literal, non-root paths. A partially supported group must not yield a
// download that silently ignores some of its entries.
func nginxLogInstallers(doc map[string]any) []logInstaller {
	if doc["status"] != "compiled" {
		return nil
	}
	type listener struct {
		host string
		port int
	}
	rows, _ := doc["websocket_entries"].([]map[string]any)
	var order []listener
	paths := make(map[listener][]string)
	invalid := make(map[listener]bool)
	for _, row := range rows {
		key := listener{strings.ToLower(stringVal(row["address"])), intVal(row["port"])}
		if row["external"] != true || key.port < 1 || key.port > 65535 || !flowconfig.WebDomain(key.host) {
			continue
		}
		path, _ := row["path"].(string)
		if _, err := (flowconfig.WebSocket{Path: path}).Resolve(key.host, key.host); err != nil || !literalWebPath.MatchString(path) {
			invalid[key] = true
			continue
		}
		if _, ok := paths[key]; !ok {
			order = append(order, key)
		}
		paths[key] = append(paths[key], path)
	}
	var tools []logInstaller
	for _, key := range order {
		if invalid[key] {
			continue
		}
		group := paths[key]
		slices.Sort(group)
		group = slices.Compact(group)
		// Encode a list of validated ASCII strings, never Python expressions
		// or Nginx directives from a graph, label or user-provided template.
		data, _ := json.Marshal(group)
		values := fmt.Sprintf("HOST, PORT, PATHS = %q, %d, %s", key.host, key.port, data)
		script := strings.Replace(nginxLogScript, "HOST, PORT, PATHS = None, None, []", values, 1)
		tools = append(tools, logInstaller{key.host, key.port, group, script, fmt.Sprintf("%x", sha256.Sum256([]byte(script)))})
	}
	return tools
}
