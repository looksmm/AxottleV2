package flowtools

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/looksmm/axottle/internal/tcprelay"
)

func TestRelayDoesNotChangeBridgeProfile(t *testing.T) {
	in := balancedPoolInput()
	direct, _, _ := buildDirectCompilePlan(in)
	const id = "node-ru5"
	n := in.Nodes[id]
	b := tcprelay.Binding{ID: "relay", Target: id, Config: tcprelay.Config{ListenIP: "1.1.1.1", Port: 8443, Limit: 256, TargetIP: n.IP, ServerName: n.Domain}}
	in.Relays = map[string]tcprelay.Binding{id: b}
	in.Configurator.Relays = `{"node-ru5":"relay"}`
	doc, ok, err := buildDirectCompilePlan(in)
	if err != nil || !ok || doc["status"] != "compiled" {
		t.Fatal(err, doc["issues"])
	}
	if direct["revision"] == doc["revision"] || !reflect.DeepEqual(direct["profiles"], doc["profiles"]) {
		t.Fatal("plan must change without changing server profiles")
	}
	raw, _ := json.Marshal(doc)
	var compiled compiledPlanDoc
	if err = json.Unmarshal(raw, &compiled); err != nil || compiled.Relays[id] != b {
		t.Fatal("lost reviewed relay", err)
	}
	pe := pushedEntry{NodeID: id, ProfileUUID: "uuid", InboundUUID: "in", HostAddress: n.Domain, HostPort: 443}
	pe.setRelay(b)
	if pe.NodeID != id || pe.ProfileUUID != "uuid" || pe.InboundUUID != "in" || pe.HostAddress != b.ListenIP || pe.HostPort != 8443 || pe.SNI != n.Domain {
		t.Fatal(pe)
	}
	in.Blocks[1].Data["security"] = "tls"
	doc, _, _ = buildDirectCompilePlan(in)
	if doc["status"] != "failed" {
		t.Fatal("unsupported transport accepted")
	}
}
