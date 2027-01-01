package flowprobe

import (
	"context"
	"encoding/json"
	"maps"
	"net"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2/internal/xraycfg"
)

// Delivery is returned only to an authorized operator during the explicit
// subscription check. Indices refer to the issued list, never to user IDs.
type Delivery struct {
	Profiles []DeliveredProfile `json:"profiles"`
	Checked  int                `json:"checked"`
	Matched  int                `json:"matched"`
	Legacy   int                `json:"legacy"`
	FlatCopy *bool              `json:"flat_copy,omitempty"`
	Issue    string             `json:"issue,omitempty"`
}

type DeliveredProfile struct {
	Index        int             `json:"index"`
	Expected     int             `json:"expected"`
	Routes       []DeliveredPath `json:"routes"`
	Issues       []string        `json:"issues,omitempty"`
	SharedEntry  bool            `json:"shared_entry,omitempty"`
	SharedTarget bool            `json:"shared_target,omitempty"`
	SharedWith   []int           `json:"shared_with,omitempty"`
}

type DeliveredPath struct {
	Index int `json:"index"`
	xraycfg.TransportFacts
	Differences []string `json:"differences,omitempty"`
}

func (d Delivery) OK() bool {
	if d.Issue != "" || d.Checked == 0 || d.Matched != d.Checked || len(d.Profiles) == 0 {
		return false
	}
	for _, p := range d.Profiles {
		if len(p.Issues) > 0 || len(p.Routes) != p.Expected || p.Expected == 0 {
			return false
		}
	}
	return true
}

type deliveryTemplate struct {
	UUID, TemplateType string
	TemplateJSON       map[string]any
}

type expectedPath struct {
	host    host
	prefix  string
	peer    xraycfg.Destination
	matched bool
}

// InspectDelivery never executes the received document or follows any of
// its links. API paths come solely from bindings in the connection catalog.
// The temporary catalog has no probe user privileges and is never dialled.
func InspectDelivery(ctx context.Context, user string, profiles []map[string]any, read func(context.Context, string, any) error) Delivery {
	if len(profiles) == 0 || len(profiles) > 64 || !uuid.MatchString(user) || read == nil {
		return Delivery{Issue: "format"}
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	left := 96
	c := catalog{user: user, allowed: map[string]bool{}, profiles: map[string]profile{}}
	c.get = func(ctx context.Context, path string, v any) error {
		left--
		if left < 0 || ctx.Err() != nil {
			return context.Canceled
		}
		return read(ctx, path, v)
	}
	if c.get(ctx, "/hosts", &c.hosts) != nil || len(c.hosts) > 8192 {
		return Delivery{Issue: "catalog"}
	}
	visible := map[string][]host{}
	for _, h := range c.hosts {
		if h.IsDisabled || !uuid.MatchString(h.UUID) || !uuid.MatchString(h.Inbound.ConfigProfileInboundUUID) {
			continue
		}
		if !h.IsHidden {
			visible[h.Remark] = append(visible[h.Remark], h)
		}
		c.allowed[h.Inbound.ConfigProfileInboundUUID] = true
	}
	var d Delivery
	dependencies := dependencyIndex{}
	seen := map[string]bool{}
	templates := map[string]deliveryTemplate{}
	for i, doc := range profiles {
		if ctx.Err() != nil || left < 0 {
			d.Issue = "catalog_limit"
			break
		}
		d.Profiles = append(d.Profiles, DeliveredProfile{Index: i + 1, Routes: []DeliveredPath{}})
		p := &d.Profiles[i]
		label, _ := doc["remarks"].(string)
		choices := visible[label]
		if label == "" || len(choices) != 1 || seen[label] {
			p.Issues = []string{"host_binding"}
			continue
		}
		seen[label] = true
		main := choices[0]
		tid := main.XrayJSONTemplateUUID
		t, ok := templates[tid]
		if !ok {
			if !uuid.MatchString(tid) || c.get(ctx, "/subscription-templates/"+tid, &t) != nil ||
				t.UUID != tid || t.TemplateType != "XRAY_JSON" || t.TemplateJSON == nil {
				p.Issues = []string{"template"}
				continue
			}
			templates[tid] = t
		}
		for _, k := range []string{"routing", "dns", "observatory", "burstObservatory"} {
			if !reflect.DeepEqual(t.TemplateJSON[k], doc[k]) {
				p.Issues = append(p.Issues, k)
			}
		}
		paths, ok := c.deliveryPaths(ctx, main, t.TemplateJSON)
		if !ok {
			p.Issues = append(p.Issues, "source_binding")
			continue
		}
		p.Expected = len(paths)
		for _, path := range paths {
			dependencies.add(d.Profiles, path.host, c.deliveryTarget(path.host))
		}
		p.compare(doc, t.TemplateJSON, paths)
		for _, r := range p.Routes {
			d.Checked++
			if len(r.Differences) == 0 {
				d.Matched++
			}
			if r.Legacy {
				d.Legacy++
			}
		}
		if d.Checked > 512 {
			return Delivery{Issue: "format"}
		}
	}
	for i := range d.Profiles {
		slices.Sort(d.Profiles[i].SharedWith)
	}
	return d
}

// Only literal, anchored Axottle prefixes can be used to select hidden
// hosts. An arbitrary Remnawave regular expression is not an ownership proof.
var deliveryPrefix = regexp.MustCompile(`^\^axo_[a-z0-9-]{1,32}_(ai_)?[dr]_$`)

func (c *catalog) deliveryPaths(ctx context.Context, main host, tpl map[string]any) ([]expectedPath, bool) {
	var paths []expectedPath
	seen := map[string]bool{}
	add := func(h host, prefix string) bool {
		if seen[h.UUID] || !uuid.MatchString(h.UUID) || len(paths) >= 64 {
			return false
		}
		seen[h.UUID] = true
		r := c.dial(ctx, h, "")
		if r.problem != "" || r.outbound == nil {
			return false
		}
		out := maps.Clone(r.outbound)
		st, _ := r.outbound["settings"].(map[string]any)
		if st == nil {
			return false
		}
		st = maps.Clone(st)
		st["address"] = r.address
		out["settings"] = st
		peer, err := xraycfg.Project(out)
		if err != nil {
			return false
		}
		paths = append(paths, expectedPath{host: h, prefix: prefix, peer: peer})
		return true
	}
	if tpl["remnawave"] == nil {
		if !add(main, "proxy") {
			return nil, false
		}
		return paths, true
	}
	meta, _ := tpl["remnawave"].(map[string]any)
	groups, _ := meta["injectHosts"].([]any)
	if len(groups) == 0 || len(groups) > 4 {
		return nil, false
	}
	for _, v := range groups {
		g, _ := v.(map[string]any)
		sel, _ := g["selector"].(map[string]any)
		pattern, _ := sel["pattern"].(string)
		if g["selectFrom"] != "HIDDEN" || sel["type"] != "remarkRegex" || !deliveryPrefix.MatchString(pattern) {
			return nil, false
		}
		prefix := pattern[1:]
		if g["tagPrefix"] != strings.ToUpper(prefix) {
			return nil, false
		}
		before := len(paths)
		for _, h := range c.hosts {
			if !h.IsHidden || h.IsDisabled || !strings.HasPrefix(h.Remark, prefix) {
				continue
			}
			if !add(h, strings.ToUpper(prefix)) {
				return nil, false
			}
		}
		if len(paths) == before {
			return nil, false
		}
	}
	return paths, true
}

// Only inspect the inbound already verified by dial. The origin may be a
// local socket, an old numeric port or a shared external endpoint. Never
// resolve an operator-supplied name, dial it or return the target itself.
func (c *catalog) deliveryTarget(h host) string {
	p := c.profiles[h.Inbound.ConfigProfileUUID]
	var tag string
	for _, ref := range p.Inbounds {
		if ref.UUID == h.Inbound.ConfigProfileInboundUUID {
			tag = ref.Tag
		}
	}
	for _, in := range p.Config.Inbounds {
		s := in.StreamSettings
		if tag == "" || tag != in.Tag || s.Security != "reality" {
			continue
		}
		var target string
		if json.Unmarshal(s.RealitySettings.Target, &target) != nil || target == "" {
			_ = json.Unmarshal(s.RealitySettings.Dest, &target)
		}
		name, port, err := net.SplitHostPort(target)
		n, parseErr := strconv.ParseUint(port, 10, 16)
		if err != nil || parseErr != nil || n == 0 {
			return ""
		}
		name = strings.TrimSuffix(strings.ToLower(name), ".")
		if name == "" || name == "localhost" || strings.HasSuffix(name, ".localhost") {
			return ""
		}
		if ip, err := netip.ParseAddr(name); err == nil {
			ip = ip.Unmap()
			if !ip.IsGlobalUnicast() || ip.IsPrivate() {
				return ""
			}
			name = ip.String()
		}
		return net.JoinHostPort(name, strconv.Itoa(int(n)))
	}
	return ""
}

// Each transport can share a host, registered inbound or external TLS target.
// Only positive matches are evidence. Different names do not establish that
// two paths are independent. Retain at most one entry per key and profile.
type dependencyIndex map[string][]int

func (index dependencyIndex) add(rows []DeliveredProfile, h host, target string) {
	current := len(rows) - 1
	link := func(i, j int) {
		if !slices.Contains(rows[i].SharedWith, j+1) {
			rows[i].SharedWith = append(rows[i].SharedWith, j+1)
		}
	}
	observe := func(key string, origin bool) {
		seen := index[key]
		if len(seen) > 0 && seen[len(seen)-1] == current {
			if origin {
				rows[current].SharedTarget = true
			} else {
				rows[current].SharedEntry = true
			}
			return
		}
		for _, old := range seen {
			for _, i := range []int{current, old} {
				if origin {
					rows[i].SharedTarget = true
				} else {
					rows[i].SharedEntry = true
				}
			}
			link(old, current)
			link(current, old)
		}
		index[key] = append(seen, current)
	}
	if h.Address != "" {
		observe("address:"+strings.TrimSuffix(strings.ToLower(h.Address), "."), false)
	}
	if h.Inbound.ConfigProfileInboundUUID != "" {
		observe("inbound:"+h.Inbound.ConfigProfileInboundUUID, false)
	}
	if target != "" {
		observe("target:"+target, true)
	}
}

// A correct tunnel is not enough if a generated fallback tag cannot be
// resolved or a static block, direct or DNS outbound has changed. Match the
// set of allocated tags within each group independently of the host order.
func deliveryTags(paths []expectedPath) map[string]string {
	n := map[string]int{}
	tags := map[string]string{}
	for _, path := range paths {
		prefix := path.prefix
		n[prefix]++
		tag := prefix
		if n[prefix] > 1 {
			tag += "-" + strconv.Itoa(n[prefix])
		}
		tags[tag] = prefix
	}
	return tags
}

func (p *DeliveredProfile) compare(doc, tpl map[string]any, paths []expectedPath) {
	list, _ := doc["outbounds"].([]any)
	if len(list) == 0 || len(list) > 128 {
		p.Issues = append(p.Issues, "outbounds")
		return
	}
	static, ok := tpl["outbounds"].([]any)
	if !ok && tpl["outbounds"] != nil {
		p.Issues = append(p.Issues, "outbounds")
		return
	}
	fixed := make([]any, 0, len(static))
	tags := deliveryTags(paths)
	seen := map[string]bool{}
	type candidate struct {
		index int
		tag   string
		peer  xraycfg.Destination
	}
	var unresolved []candidate
	for i, raw := range list {
		o, _ := raw.(map[string]any)
		tag, _ := o["tag"].(string)
		if tag == "" || seen[tag] {
			p.Issues = append(p.Issues, "outbound_tag")
			return
		}
		seen[tag] = true
		switch o["protocol"] {
		case "dns", "blackhole", "loopback", "freedom":
			fixed = append(fixed, o)
			continue
		}
		index := len(p.Routes)
		peer, err := xraycfg.Project(o)
		p.Routes = append(p.Routes, DeliveredPath{Index: i + 1, TransportFacts: peer.Facts()})
		if err != nil {
			p.Routes[index].Differences = []string{"transport"}
			continue
		}
		found := false
		for j := range paths {
			path := &paths[j]
			if path.matched || tags[tag] != path.prefix || len(path.peer.Differences(peer)) > 0 {
				continue
			}
			path.matched = true
			found = true
			break
		}
		if !found {
			unresolved = append(unresolved, candidate{index, tag, peer})
		}
	}
	if !slices.EqualFunc(fixed, static, reflect.DeepEqual) {
		p.Issues = append(p.Issues, "outbounds")
	}
	// Match exact destinations first. A reordering within a group or the
	// first missing member should not make every later path look different.
	for _, u := range unresolved {
		best := -1
		var diff []string
		for i, path := range paths {
			if path.matched || tags[u.tag] != path.prefix {
				continue
			}
			fields := path.peer.Differences(u.peer)
			if best < 0 || len(fields) < len(diff) {
				best, diff = i, fields
			}
		}
		if best >= 0 {
			paths[best].matched = true
		} else {
			diff = []string{"selector"}
		}
		p.Routes[u.index].Differences = diff
	}
	if len(paths) != len(p.Routes) || slices.ContainsFunc(paths, func(e expectedPath) bool { return !e.matched }) {
		p.Issues = append(p.Issues, "coverage")
	}
}
