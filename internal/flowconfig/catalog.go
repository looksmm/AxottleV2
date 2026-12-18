package flowconfig

import "slices"

// These are graph types, not palette presets. Fixed endpoints are readable but
// never offered by the UI as draggable blocks.
var flowTypes = []string{"gateway_root", "entry_node", "transit_node", "external_ingress", "l4_relay", RelayBlock, "external_transit_node", "warp", "external_proxy", "blackhole", "internet"}
var poolTypes = []string{"gateway_root", "pool_output", "transit_node", "route_rule", "external_transit_node", "warp", "external_proxy", "blackhole", "internet"}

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
