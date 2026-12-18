package flowconfig

import "slices"

// These are graph types, not palette presets. A native editor may only add
// types the selected compiler can execute. Existing graphs are always readable.
var flowTypes = []string{"gateway_root", "entry_node", "transit_node", "internet", "warp", RelayBlock}
var poolTypes = []string{"gateway_root", "pool_output", "transit_node", "warp", "internet"}

func BlockTypes(pool bool) []string {
	if pool {
		return slices.Clone(poolTypes)
	}
	return slices.Clone(flowTypes)
}
func SupportsBlock(kind string, pool bool) bool {
	if pool {
		return slices.Contains(poolTypes, kind)
	}
	return slices.Contains(flowTypes, kind)
}
