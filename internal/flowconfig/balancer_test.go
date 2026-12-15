package flowconfig

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestBalancerDefaultsAndOverrides(t *testing.T) {
	for _, tc := range []struct {
		create      bool
		input, want string
	}{
		{true, "null", string(recommended.Balancer)},
		{true, "{}", string(recommended.Balancer)},
		{true, `{"pingConfig":{"sampling":7}}`, `{"strategy":{"type":"leastPing"},"pingConfig":{"sampling":7}}`},
		{false, `{"strategy":{"type":"leastPing","settings":{"expected":3}},"pingConfig":{"sampling":5}}`, `{"strategy":{"type":"leastPing"},"pingConfig":{"sampling":5}}`},
		{true, `{"strategy":{"type":"leastLoad","settings":{"expected":2}}}`, `{"strategy":{"type":"leastLoad","settings":{"expected":2}}}`},
		{false, "{}", "{}"},
	} {
		var in, want, got map[string]any
		if json.Unmarshal([]byte(tc.input), &in) != nil || json.Unmarshal([]byte(tc.want), &want) != nil || json.Unmarshal(BalancerJSON(in, tc.create), &got) != nil || !reflect.DeepEqual(want, got) {
			t.Fatalf("%s got %v want %v", tc.input, got, want)
		}
	}
}
