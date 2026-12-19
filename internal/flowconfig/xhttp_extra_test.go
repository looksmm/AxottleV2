package flowconfig

import (
	"encoding/json"
	"testing"
)

func TestXHTTPBlockExtra(t *testing.T) {
	for _, c := range []struct {
		raw   string
		valid bool
	}{
		{`{}`, true}, {`{"xmux":{"maxConnections":4,"maxConcurrency":"0","hKeepAlivePeriod":-1},"xPaddingBytes":"100-1000"}`, true},
		{`{"xmux":{"maxConcurrency":"8-32","maxConnections":0,"cMaxReuseTimes":32,"hMaxReusableSecs":"200-600"}}`, true},
		{`{"downloadSettings":{}}`, false}, {`{"xPaddingBytes":"300-100"}`, false}, {`{"xmux":{"maxConcurrency":2,"maxConnections":4}}`, false},
		{`{"xmux":{"hKeepAlivePeriod":"1-3"}}`, false}, {`{"xmux":null}`, false}, {`{"xmux":{"hMaxRequestTimes":-2}}`, false}, {`{"xmux":{"maxConnections":3.5}}`, false}, {`{"xmux":{"fake":1}}`, false},
	} {
		var x any
		if json.Unmarshal([]byte(c.raw), &x) != nil {
			t.Fatal(c.raw)
		}
		v, e := ParseXHTTPExtra(x)
		if (e == nil) != c.valid {
			t.Fatal(c.raw, e)
		}
		if c.valid && v.Extra(nil) != nil {
			again, e := ParseXHTTPExtra(v.Extra(nil))
			if e != nil || again != v {
				t.Fatal(again, v, e)
			}
		}
	}
}
