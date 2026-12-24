package nativeengine

import (
	"testing"

	"github.com/looksmm/AxottleV2-sdk/agenttasks"
)

func TestManagedSiteTaskPermissions(t *testing.T) {
	ctx := t.Context()
	flow := agenttasks.WithFlowSite(ctx)
	for _, tc := range []struct {
		grants []string
		manage bool
	}{
		{nil, false},
		{[]string{"nodes.edit"}, false},
		{[]string{"selfsteal.manage"}, false},
		{[]string{"selfsteal.manage", "nodes.edit"}, true},
	} {
		op := &Operator{Permissions: append([]string{"nodes.operate"}, tc.grants...)}
		if !canRunWebConfig(ctx, op, "read") || canRunWebConfig(ctx, op, "site_rebind") ||
			canRunWebConfig(ctx, op, "normalize_local") != tc.manage {
			t.Errorf("unexpected site permissions for %v", op.Permissions)
		}
		for _, action := range []string{"normalize_public", "flow_check", "flow_stage", "flow_release", "flow_restore"} {
			if canRunWebConfig(ctx, op, action) || canRunWebConfig(flow, op, action) != tc.manage {
				t.Errorf("unexpected %s permissions for %v", action, op.Permissions)
			}
		}
	}
}
