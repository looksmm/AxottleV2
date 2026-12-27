package geoassets

import "errors"

// CustomFlowRules reads a decoded, previously published client template.
// Rebuild generated selectors from the reviewed policy and topology, even
// when a pool, the AI route or the entire project policy has been removed.
func CustomFlowRules(doc object, inject bool, prefix string) ([]any, error) {
	if !validTemplate(doc, inject, prefix) {
		return nil, errors.New("структура шаблона изменилась, сохранить правила автоматически нельзя")
	}
	rules := doc["routing"].(object)["rules"].([]any)
	var custom []any
	for _, raw := range rules[:len(rules)-1] {
		r := raw.(object)
		if managedRule(r) || r["ruleTag"] == "AXO-CLIENT-AI" {
			continue
		}
		if inject && generatedInjectRule(r) {
			continue
		}
		custom = append(custom, r)
	}
	return custom, nil
}

// Match complete untagged built-ins only. A rule with an additional
// constraint (or an operator's ruleTag) must survive the round trip.
func generatedInjectRule(r object) bool {
	if len(r) == 4 && r["outboundTag"] == "axo-dns-out" && r["network"] == "tcp,udp" && r["port"] == "53" {
		return true
	}
	return legacyIPv6Block(r) || len(r) == 3 && (r["balancerTag"] == "axo-reserve" && singleton(r, "inboundTag", "axo-reserve-in") ||
		r["balancerTag"] == "axo-ai-reserve" && singleton(r, "inboundTag", "axo-ai-reserve-in"))
}

func legacyIPv6Block(r object) bool {
	return len(r) == 3 && r["type"] == "field" && r["outboundTag"] == "axo-block" && singleton(r, "ip", "::/0")
}
