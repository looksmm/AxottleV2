package statuspage

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestPublicProjection(t *testing.T) {
	h := history{}
	h.record(time.Now(), []string{"DE", "PL", "subscription"}, sample{"DE": down, "PL": up, "subscription": down})
	p := record{Draft: Settings{Brand: "private", Countries: []string{"DE"}}, Published: &Settings{Brand: "visible", Countries: []string{"PL"}}, Archive: h}
	f := projectFeed(p, false)
	if len(f.Items) != 1 || f.Items[0].Key != "PL" || len(f.Events) != 0 {
		t.Fatal(f)
	}
	b, _ := json.Marshal(f)
	if strings.Contains(string(b), "private") || strings.Contains(string(b), `"DE"`) {
		t.Fatal("draft leaked")
	}
	if len(projectFeed(p, true).Events) != 1 {
		t.Fatal("preview should show only its own event")
	}
}
func TestExternalLink(t *testing.T) {
	for s, ok := range map[string]bool{"": true, "https://status.example.org": true, "http://status.example.org": false, "https://fake.example.org/x": false, "https://x@status.example.org": false, "javascript:alert(1)": false} {
		if validOrigin(s) != ok {
			t.Error(s)
		}
	}
}
