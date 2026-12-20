package nativeengine

import (
	"encoding/json"
	"github.com/looksmm/AxottleV2/internal/flowconfig"
	"strings"
	"testing"
)

func TestRestoreEditorMetadata(t *testing.T) {
	raw := `{"editor":{"zoom":2},"blocks":[{"id":"a","type":"entry","custom":"keep"},{"id":"b","type":"transit"}],"edges":[{"source_block_id":"a","target_block_id":"b","curve":"custom","condition":{"priority":22}}]}`
	var graph struct {
		Blocks []flowconfig.GraphBlock
		Edges  []flowconfig.GraphEdge
	}
	if err := json.Unmarshal([]byte(raw), &graph); err != nil {
		t.Fatal(err)
	}
	if err := normalizeGraph(graph.Blocks, graph.Edges); err != nil {
		t.Fatal(err)
	}
	out, err := restoredDraftSnapshot(raw, graph.Blocks, graph.Edges)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{`"custom":"keep"`, `"curve":"custom"`, `"editor":{"zoom":2}`, `"priority":22`, graph.Edges[0].ID} {
		if !strings.Contains(out, part) {
			t.Fatal(out)
		}
	}
	if strings.Contains(out, "position_x") || strings.Contains(out, "status") {
		t.Fatal(out)
	}
}
