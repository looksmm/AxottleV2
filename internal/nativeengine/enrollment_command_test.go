package nativeengine

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNativeInstallCommand(t *testing.T) {
	r := httptest.NewRequest("POST", "https://panel.example:8443/api", nil)
	token := "axe_" + strings.Repeat("a", 48)
	r.Header.Set("X-Forwarded-Host", "other.example; exit")
	cmd := nodeInstallCommand(r, "node-1", token)
	for _, want := range []string{"https://panel.example:8443/install/looksmm-agent.sh", "AXE_NODE_ID=node-1", "AXE_TOKEN=" + token, `bash "$f"`} {
		if !strings.Contains(cmd, want) || strings.Contains(cmd, "other.example") {
			t.Fatal(cmd)
		}
	}
	r.Host = "other.example;exit"
	if nodeInstallCommand(r, "node-1", token) != "" {
		t.Fatal("unsafe host")
	}
}
