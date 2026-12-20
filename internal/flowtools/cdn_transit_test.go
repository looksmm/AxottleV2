package flowtools

import (
	"context"
	"errors"
	"testing"

	"github.com/looksmm/AxottleV2/internal/availability"
)

func TestCDNTransitPlan(t *testing.T) {
	f := yandexFixture()
	f.Blocks[1].Data["cdn_family"] = "ipv4"
	p := readPalette(t, f, "compiled")
	n := f.Nodes["node-ru5"]
	e := &p.Profiles[0]
	for _, test := range []struct{ mode, expected string }{{"all", "error"}, {"missing", "warning"}, {"partial", "warning"}, {"unknown", "warning"}, {"ok", ""}} {
		t.Run(test.mode, func(t *testing.T) {
			doc := map[string]any{"status": "compiled"}
			calls := 0
			checkCDNTransit(t.Context(), "p", "entry", n, e, doc, func(_ context.Context, project, node string, targets []availability.TransitExit) ([]availability.TransitResult, error) {
				calls++
				if node != n.ID || project != "p" || len(targets) < 2 {
					t.Fatal(targets)
				}
				if test.mode == "unknown" {
					return nil, errors.New("offline")
				}
				var res []availability.TransitResult
				for _, target := range targets {
					if target.Address != f.Nodes[target.ID].IP {
						t.Fatal(target)
					}
					code := "tcp"
					if test.mode == "ok" || test.mode == "partial" && target.ID == "node-ne1" {
						code = "ok"
					}
					res = append(res, availability.TransitResult{IP: target.Address, Name: target.ID, Active: test.mode != "missing", Code: code})
				}
				return res, nil
			})
			issues, _ := doc["issues"].([]map[string]any)
			if calls != 1 || (len(issues) > 0) != (test.expected != "") || (doc["status"] == "failed") != (test.expected == "error") {
				t.Fatalf("calls=%d %v", calls, doc)
			}
			for _, x := range issues {
				if x["severity"] != test.expected || x["block_id"] == "" || x["code"] != "flow.cdn_transit" {
					t.Fatal(x)
				}
			}
		})
	}
}
