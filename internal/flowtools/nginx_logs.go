package flowtools

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"strings"

	"github.com/looksmm/axottle/internal/flowconfig"
)

//go:embed nginx_logs.py
var nginxLogScript string

type logInstaller struct {
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Script string `json:"script"`
	SHA256 string `json:"sha256"`
}

// Use only the validated authority. A graph may contain arbitrary user
// strings in labels, paths or descriptions. None of those belong in code.
func nginxLogInstallers(doc map[string]any) []logInstaller {
	if doc["status"] != "compiled" {
		return nil
	}
	rows, _ := doc["websocket_entries"].([]map[string]any)
	seen := map[string]bool{}
	var tools []logInstaller
	for _, row := range rows {
		host := strings.ToLower(stringVal(row["address"]))
		port := intVal(row["port"])
		if row["external"] != true || seen[host] || port < 1 || port > 65535 || !flowconfig.WebDomain(host) {
			continue
		}
		seen[host] = true
		script := strings.Replace(nginxLogScript, "HOST, PORT = None, None", fmt.Sprintf("HOST, PORT = %q, %d", host, port), 1)
		tools = append(tools, logInstaller{host, port, script, fmt.Sprintf("%x", sha256.Sum256([]byte(script)))})
	}
	return tools
}
