package flowtools

import (
	"context"
	"net/netip"
	"slices"
	"strings"

	"github.com/looksmm/AxottleV2-sdk/availability"
)

type checkTransit func(context.Context, string, string, []availability.TransitExit) ([]availability.TransitResult, error)

// Group by the parent transit block, so a reachable default route cannot
// conceal a completely unreachable filtered pool (or vice versa).
func checkCDNTransit(ctx context.Context, project, entryBlock string, n nodeMeta, pr *compiledProfile, doc map[string]any, probe checkTransit) {
	if len(pr.CDNRoutes) == 0 {
		return
	}
	groups := map[string]map[string]bool{}
	ids := map[string]string{}
	var exits []availability.TransitExit
	var skipped bool
	for _, v := range sliceAny(pr.Body["outbounds"]) {
		o, _ := v.(map[string]any)
		tag := stringVal(o["tag"])
		leg, ok := pr.CDNRoutes[tag]
		if !ok {
			continue
		}
		block, _, _ := strings.Cut(pr.OutboundBlockIDs[tag], "/pool/")
		if groups[block] == nil {
			groups[block] = map[string]bool{}
		}
		settings, _ := o["settings"].(map[string]any)
		peers := sliceAny(settings["vnext"])
		nodes := pr.OutboundNodeIDs[tag]
		ip, err := netip.ParseAddr(leg.Address)
		supported := err == nil && len(nodes) == 1 && len(peers) == 1 && o["protocol"] == "vless"
		if supported {
			peer, _ := peers[0].(map[string]any)
			supported = intVal(peer["port"]) == 2053 && stringVal(peer["address"]) == ip.String()
		}
		if !supported {
			skipped = true
			groups[block][""] = true
			continue
		}
		groups[block][leg.Address] = true
		if ids[leg.Address] == "" {
			ids[leg.Address] = nodes[0]
			exits = append(exits, availability.TransitExit{ID: nodes[0], Address: leg.Address})
		}
	}
	if skipped {
		bindingIssue(doc, n, entryBlock, "flow.cdn_transit", "warning", n.Name+" · Проверка TCP/2053 доступна только для выходов с явным IPv4 или IPv6 и стандартным портом.")
	}
	if len(exits) == 0 {
		return
	}
	res, err := probe(ctx, project, n.ID, exits)
	if err != nil {
		bindingIssue(doc, n, entryBlock, "flow.cdn_transit", "warning", n.Name+" · "+err.Error())
		return
	}
	var blocks []string
	for b := range groups {
		blocks = append(blocks, b)
	}
	slices.Sort(blocks)
	for _, block := range blocks {
		var failed, pending []string
		for _, x := range res {
			if !groups[block][x.IP] || x.Code != "tcp" {
				continue
			}
			// A new transit listener and its source-specific firewall rule
			// are provisioned by Apply. A refused connection before that
			// cannot establish a routing failure for this pool.
			if !x.Active {
				pending = append(pending, x.Name)
				continue
			}
			failed = append(failed, x.Name)
		}
		if len(pending) > 0 {
			slices.Sort(pending)
			bindingIssue(doc, n, block, "flow.cdn_transit_pending", "info", n.Name+" · Транзитный вход TCP/2053 для «"+strings.Join(pending, "», «")+"» ещё не подтверждён. Core настроит его при применении Flow. Проверьте соединение после применения.")
		}
		if len(failed) == 0 {
			continue
		}
		severity := "warning"
		if len(failed) == len(groups[block]) {
			severity = "error"
		}
		slices.Sort(failed)
		bindingIssue(doc, n, block, "flow.cdn_transit", severity, n.Name+" · CDN и Nginx отвечают. С входной ноды недоступен TCP/2053 до "+strings.Join(failed, ", ")+". Проверьте маршрут и доступ к порту на выходе или выберите другой пул.")
	}
}
