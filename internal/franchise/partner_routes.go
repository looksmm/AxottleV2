package franchise

import (
	"bytes"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/looksmm/AxottleV2-engine/runtime/subpool"
)

// Each additional gateway serves one enrolled SUB in one connection.
// The original two-field edgeSettings file remains valid on Core and the gate.
type partnerGateway struct {
	Project, Connection, Node, IP, Key string
}

type partnerRoutes struct {
	primary edgeSettings
	byNode  map[string]partnerGateway
	pending []string
	managed map[string]gatewayRegistration
	invalid bool
}

func readPartnerGateways(primary edgeSettings) (map[string]partnerGateway, error) {
	path := os.Getenv("AXOTTLE_FRANCHISE_EDGES")
	var owner uint32
	if path == "" {
		path = "/etc/axottle/franchise-edges.json"
	} else {
		// An unprivileged process can use an explicit private path of its own.
		owner = uint32(os.Geteuid())
	}
	if !filepath.IsAbs(path) {
		return nil, errDomain
	}
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !st.Mode().IsRegular() {
		return nil, errDomain
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errDomain
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !os.SameFile(st, info) || (info.Mode().Perm() != 0600 && info.Mode().Perm() != 0400) {
		return nil, errDomain
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || (stat.Uid != 0 && stat.Uid != owner) {
		return nil, errDomain
	}
	raw, err := io.ReadAll(io.LimitReader(file, 65537))
	if err != nil || len(raw) > 65536 {
		return nil, errDomain
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var records []partnerGateway
	if dec.Decode(&records) != nil || records == nil || dec.Decode(new(any)) != io.EOF {
		return nil, errDomain
	}
	byNode := make(map[string]partnerGateway, len(records))
	keys := map[string]bool{primary.Key: true}
	ips := map[string]bool{primary.IP: true}
	for _, v := range records {
		ip, err := netip.ParseAddr(v.IP)
		if !idRE.MatchString(v.Project) || !idRE.MatchString(v.Connection) || !idRE.MatchString(v.Node) ||
			v.Node == "gateway" || byNode[v.Node].Node != "" || err != nil || !ip.Is4() ||
			!ip.IsGlobalUnicast() || ip.IsPrivate() || ips[v.IP] || keys[v.Key] || len(v.Key) < 32 ||
			strings.IndexFunc(v.Key, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
			return nil, errDomain
		}
		keys[v.Key], ips[v.IP] = true, true
		byNode[v.Node] = v
	}
	return byNode, nil
}

func coreRoutes() partnerRoutes {
	main, err := coreEdge()
	if err != nil {
		// A site can run exclusively with scoped gateways. A broken default
		// configuration is not the same as an absent one.
		if _, statErr := os.Lstat(edgePathFor(coreEdgeFile)); !errors.Is(statErr, os.ErrNotExist) {
			return partnerRoutes{invalid: true}
		}
	}
	// Malformed extensions must not remap any host to the default gateway.
	extra, err := readPartnerGateways(main)
	return partnerRoutes{primary: main, byNode: extra, invalid: err != nil}
}

func (r partnerRoutes) empty() bool {
	return r.primary.IP == "" && len(r.byNode) == 0
}

func (r partnerRoutes) additional(project, connection, node, ip string) (edgeSettings, bool) {
	v, ok := r.byNode[node]
	if !ok || v.Project != project || v.Connection != connection || v.IP != ip {
		return edgeSettings{}, false
	}
	return edgeSettings{IP: v.IP, Key: v.Key}, true
}

// PartnerGateways reports additional registrations in this connection. The legacy
// gateway continues to be identified by DNSInfo.IP.
func PartnerGateways(project, connection string) map[string]string {
	return coreRoutes().gateways(project, connection)
}

func (r partnerRoutes) gateways(project, connection string) map[string]string {
	out := make(map[string]string)
	for id, v := range r.byNode {
		if v.Project == project && v.Connection == connection {
			out[id] = v.IP
		}
	}
	return out
}

func (r partnerRoutes) resolve(h partnerHost, e subpool.Entry) (edgeSettings, bool) {
	if e.Domain == "" {
		return r.primary, r.primary.IP != ""
	}
	if e.Initial || e.Domain != h.domain || e.Project == "" || e.Connection == "" || e.Project != h.project || e.Connection != h.connection || e.Node == "" || e.TXT == "" {
		return edgeSettings{}, false
	}
	if _, extra := r.byNode[e.Node]; extra {
		return r.additional(e.Project, e.Connection, e.Node, e.IP)
	}
	return r.primary, r.primary.IP != "" && e.IP == r.primary.IP
}

// Only absence of the reservation is a legacy assignment. Corrupt or
// incomplete records must not authorize the default gateway.
func (r partnerRoutes) resolveRecord(h partnerHost, raw []byte) (edgeSettings, bool) {
	var e subpool.Entry
	if raw != nil && (json.Unmarshal(raw, &e) != nil || e.Domain == "") {
		return edgeSettings{}, false
	}
	return r.resolve(h, e)
}

func (r partnerRoutes) authenticate(key string) (edgeSettings, bool) {
	if key == "" {
		return edgeSettings{}, false
	}
	if hmac.Equal([]byte(r.primary.Key), []byte(key)) {
		return r.primary, true
	}
	for _, v := range r.byNode {
		if hmac.Equal([]byte(v.Key), []byte(key)) {
			return edgeSettings{IP: v.IP, Key: v.Key}, true
		}
	}
	return edgeSettings{}, false
}
