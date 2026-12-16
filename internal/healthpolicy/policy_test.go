package healthpolicy

import (
	"slices"
	"testing"
	"time"
)

func TestPolicy(t *testing.T) {
	for _, bad := range []string{`{}`, `null`, `{"scheduler_enabled":"false"}`, `{"enabled":true,"scheduler_enabled":false}`, `{"node_reachability_interval":0}`, `{"node_service_interval":30}`, `{"unit_synthetic_interval":15}`, `{"metrics_retention_days":91}`, `{"metrics_retention_days":null}`, `{"metrics_retention_days":3.1}`, `{"https_interval":1}`, `{"peer_interval":1}`, `{"path_failures":0}`, `{"path_recoveries":-1}`, `{"path_delta":0}`, `{"path_repeat_enabled":"true"}`, `{"path_repeat_enabled":null}`, `{"path_history_days":100}`, `{"foo":true}`, `{"notification_channels":["webhook"]}`, `{"notification_channels":null}`} {
		if _, err := Default().Apply([]byte(bad), true); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	p, err := Default().Apply([]byte(`{"enabled":true,"scheduler_enabled":false,"notification_channels":["telegram","telegram"],"unit_synthetic_interval":3600}`), false)
	if err != nil || p.Scheduler || !slices.Equal(p.Channels, []string{"audit_log", "telegram"}) || p.TunnelTTL() != 65*time.Minute {
		t.Fatal(p, err)
	}
	q, err := p.Apply([]byte(`{"notification_channels":[]}`), true)
	if err != nil || q.Has("telegram") || !q.Has("audit_log") || q.Scheduler || q.Service != 120 || q.Tunnel != 3600 {
		t.Fatal(q, err)
	}
}
