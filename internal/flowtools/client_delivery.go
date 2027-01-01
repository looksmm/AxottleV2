package flowtools

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/looksmm/AxottleV2/internal/geoassets"
)

const (
	oldKeepAlive    = 600
	oldLifetime     = "1200-2400"
	mobileKeepAlive = 30
	mobileLifetime  = "180-300"
)

var errClientBinding = errors.New("Изменились привязки клиентского шаблона, хостов или входов. Проверьте действующую версию Flow.")

// The operator can tune concurrency in the deployed client template.
// Preserve an explicit choice in both Apply modes, including false. A switch
// to leastLoad has no equivalent field on burstObservatory.
func keepClientConcurrency(live, next map[string]any) error {
	previous, _ := live["observatory"].(map[string]any)
	saved, present := previous["enableConcurrency"]
	if !present || next["observatory"] == nil {
		return nil
	}
	enabled, ok := saved.(bool)
	obs, valid := next["observatory"].(map[string]any)
	if !ok || !valid || obs == nil {
		return errClientBinding
	}
	obs["enableConcurrency"] = enabled
	return nil
}

// This mode never provisions resources. Keep the live template's non-routing
// fields, including customized inbounds and outbounds. Only the compiler can
// supply the new probe and AI rule. Host selection must stay identical.
func clientDocument(flow string, live, compiled map[string]any, geo *geoassets.Policy) (map[string]any, error) {
	prefix := strings.ToUpper(shortIDPrefix(flow))
	inject := compiled["remnawave"] != nil
	custom, err := geoassets.CustomFlowRules(live, inject, prefix)
	if err != nil {
		return nil, err
	}
	if _, err := geoassets.CustomFlowRules(compiled, inject, prefix); err != nil {
		return nil, err
	}
	doc := cloneMap(live)
	rt := doc["routing"].(map[string]any)
	next := compiled["routing"].(map[string]any)
	if !reflect.DeepEqual(doc["remnawave"], compiled["remnawave"]) || !reflect.DeepEqual(rt["balancers"], next["balancers"]) {
		return nil, errClientBinding
	}
	if inject {
		if (compiled["observatory"] == nil) == (compiled["burstObservatory"] == nil) {
			return nil, errClientBinding
		}
		for _, k := range []string{"observatory", "burstObservatory"} {
			delete(doc, k)
			if compiled[k] != nil {
				doc[k] = cloneMap(compiled[k])
			}
		}
		if err := keepClientConcurrency(live, doc); err != nil {
			return nil, err
		}
		// A custom rule may appear between generated rules. Keep its original
		// payload and let ConfigureXray position it in the appropriate layer.
		var ai any
		for _, raw := range sliceAny(next["rules"]) {
			if raw.(map[string]any)["ruleTag"] == "AXO-CLIENT-AI" {
				ai = raw
			}
		}
		rules := sliceAny(rt["rules"])
		for i, raw := range rules {
			if raw.(map[string]any)["ruleTag"] != "AXO-CLIENT-AI" {
				continue
			}
			if ai == nil {
				return nil, errClientBinding
			}
			rules[i], ai = ai, nil
		}
		if ai != nil {
			return nil, errClientBinding
		}
	}
	if geo == nil {
		p := geoassets.Recommended()
		geo = &p
	}
	geo.ConfigureXray(doc, inject)
	doc = cloneMap(doc)
	kept, err := geoassets.CustomFlowRules(doc, inject, prefix)
	if err != nil || !reflect.DeepEqual(custom, kept) {
		return nil, errClientBinding
	}
	if err := checkCustomDestinations(doc, custom, inject); err != nil {
		return nil, err
	}
	if geo.Inline() {
		if err := geoassets.CheckClientSelectors(doc); err != nil {
			return nil, err
		}
	}
	return doc, nil
}

type clientChange struct {
	index                   flowResourceIndex
	template                liveClientTemplate
	after                   map[string]any
	beforeHosts, afterHosts []remnaHostSummary
	hidden, xmux            int
}

func (p *clientChange) collect(flow string, idx flowResourceIndex, hosts []remnaHostSummary) error {
	prefix := injectHostPrefix(flow)
	// The catalog is not required to return entries in the same order on
	// consecutive reads. ViewPosition itself remains part of the proof.
	slices.SortFunc(hosts, func(a, b remnaHostSummary) int { return strings.Compare(a.UUID, b.UUID) })
	selectors := map[string]bool{}
	if rw, ok := p.after["remnawave"].(map[string]any); ok {
		for _, item := range sliceAny(rw["injectHosts"]) {
			group, _ := item.(map[string]any)
			sel, _ := group["selector"].(map[string]any)
			value, ok := strings.CutPrefix(stringVal(sel["pattern"]), "^"+prefix)
			if !ok || !slices.Contains([]string{"d_", "ai_d_", "r_", "ai_r_"}, value) || group["selectFrom"] != "HIDDEN" || sel["type"] != "remarkRegex" || group["tagPrefix"] != strings.ToUpper(prefix+value) {
				return errClientBinding
			}
			selectors[prefix+value] = false
		}
	}
	seen := map[string]bool{}
	names := map[string]bool{}
	public := 0
	for _, h := range hosts {
		b, owned := idx.public[h.UUID]
		switch {
		case owned:
			if h.IsHidden || h.Inbound.ProfileUUID != b.Profile || h.Inbound.InboundUUID != b.Inbound || h.TemplateUUID != p.template.id {
				return errClientBinding
			}
			public++
		case h.TemplateUUID == p.template.id:
			// A shared template could also change a different Flow.
			return errClientBinding
		case strings.HasPrefix(h.Remark, prefix):
			if !h.IsHidden || names[h.Remark] || !idx.generatedHost(h, selectors) {
				return errClientBinding
			}
			names[h.Remark] = true
			for s := range selectors {
				if strings.HasPrefix(h.Remark, s) {
					selectors[s] = true
				}
			}
			p.hidden++
		default:
			continue
		}
		if h.IsDisabled || !remnaUUID.MatchString(h.UUID) || idx.other[h.UUID] || seen[h.UUID] {
			return errClientBinding
		}
		seen[h.UUID] = true
		p.beforeHosts = append(p.beforeHosts, h)
		if xmux, ok := h.Extra["xmux"].(map[string]any); ok && xmux["hKeepAlivePeriod"] == float64(oldKeepAlive) && xmux["hMaxReusableSecs"] == oldLifetime {
			h.Extra = cloneMap(h.Extra)
			m := h.Extra["xmux"].(map[string]any)
			m["hKeepAlivePeriod"], m["hMaxReusableSecs"] = float64(mobileKeepAlive), mobileLifetime
			p.xmux++
		}
		p.afterHosts = append(p.afterHosts, h)
	}
	if public == 0 || public != len(idx.public) {
		return errClientBinding
	}
	for _, found := range selectors {
		if !found {
			return errClientBinding
		}
	}
	return nil
}

// Validate each endpoint against a node recorded by the active Flow. A
// matching name on an unused profile is not evidence that it is still live.
func (p *clientChange) checkNodes(ctx context.Context, rw *remnawaveClient, idx flowResourceIndex) error {
	nodes := map[string]remnaNode{}
	for _, h := range p.beforeHosts {
		id := idx.nodes[h.Inbound.ProfileUUID]
		if !remnaUUID.MatchString(id) {
			return errClientBinding
		}
		n, ok := nodes[id]
		if !ok {
			var err error
			n, err = rw.getNode(ctx, id)
			if err != nil || n.UUID != id {
				return errClientBinding
			}
			nodes[id] = n
		}
		if n.ConfigProfile.ActiveConfigProfileUUID != h.Inbound.ProfileUUID || !slices.ContainsFunc(n.ConfigProfile.ActiveInbounds, func(in remnaInboundRef) bool { return in.UUID == h.Inbound.InboundUUID }) {
			return errClientBinding
		}
	}
	return nil
}

// No full Host writer here: sending an empty field can clear a manual
// override. Stop on the first failure, including a lost response. A fresh
// preview compares actual values, so completed writes need no replay.
func (p *clientChange) publish(ctx context.Context, rw *remnawaveClient, flow string) error {
	idx := p.index
	if !remnaUUID.MatchString(p.template.id) {
		return errClientBinding
	}
	for i, h := range p.afterHosts {
		if reflect.DeepEqual(h.Extra, p.beforeHosts[i].Extra) {
			continue
		}
		read := func(want remnaHostSummary) bool {
			var got remnaHostSummary
			return rw.call(ctx, http.MethodGet, "/hosts/"+h.UUID, nil, &got) == nil && reflect.DeepEqual(got, want)
		}
		if !read(p.beforeHosts[i]) {
			return errClientBinding
		}
		if rw.patchHost(ctx, h.UUID, map[string]any{"xhttpExtraParams": h.Extra}) != nil || !read(h) {
			return errors.New("Remnawave не подтвердил обновление XMUX. Проверьте хосты перед повторным предпросмотром.")
		}
	}
	// Check all bindings again after a batch, including new or reassigned
	// Hosts that might now consume the same template.
	live, err := rw.listHosts(ctx)
	check := &clientChange{template: p.template, after: p.after}
	if err != nil || check.collect(flow, idx, live) != nil || !reflect.DeepEqual(check.beforeHosts, p.afterHosts) || check.checkNodes(ctx, rw, idx) != nil {
		return errClientBinding
	}
	if !reflect.DeepEqual(p.template.before, p.after) {
		if _, err := rw.upsertTemplate(ctx, p.template, p.after); err != nil {
			return errors.New("Remnawave не подтвердил обновление шаблона. Проверьте привязки перед повторным предпросмотром.")
		}
	}
	got, err := rw.readClientTemplate(ctx, p.template)
	if err != nil || !reflect.DeepEqual(got, p.after) {
		return errClientBinding
	}
	return nil
}
