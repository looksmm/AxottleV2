package flowtools

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// Entry profiles are shared, even those named after a single Flow. Remove
// only generated VLESS outbounds using its verified System credential and
// selectors that exclusively resolve to those tags. Never replace an inbound.
func pruneEntry(cfg map[string]any, flow, vless string) (map[string]any, error) {
	if !remnaUUID.MatchString(vless) {
		return nil, errUnsafeRemoval
	}
	next := cloneMap(cfg)
	out := sliceAny(next["outbounds"])
	gone := map[string]bool{}
	keep := []any{}
	for _, o := range out {
		ob, _ := o.(map[string]any)
		tag := stringVal(ob["tag"])
		raw, _ := json.Marshal(ob)
		if !strings.Contains(string(raw), vless) {
			keep = append(keep, o)
			continue
		}
		if !strings.HasPrefix(tag, "transit-member-") || ob["protocol"] != "vless" {
			return nil, errUnsafeRemoval
		}
		settings, _ := ob["settings"].(map[string]any)
		if settings["id"] != vless {
			hops := sliceAny(settings["vnext"])
			if len(hops) != 1 {
				return nil, errUnsafeRemoval
			}
			hop, _ := hops[0].(map[string]any)
			users := sliceAny(hop["users"])
			if len(users) != 1 {
				return nil, errUnsafeRemoval
			}
			user, _ := users[0].(map[string]any)
			if user["id"] != vless {
				return nil, errUnsafeRemoval
			}
		}
		gone[tag] = true
	}
	if len(gone) == 0 {
		return nil, nil
	}
	if len(keep) == 0 || removalHash(keep[0]) != removalHash(out[0]) {
		return nil, errUnsafeRemoval
	}
	next["outbounds"] = keep
	routing, _ := next["routing"].(map[string]any)
	if routing == nil {
		return nil, errUnsafeRemoval
	}
	bal := map[string]bool{}
	bs := []any{}
	for _, v := range sliceAny(routing["balancers"]) {
		b, _ := v.(map[string]any)
		tag := stringVal(b["tag"])
		selectors := sliceStrings(b["selector"])
		matches := 0
		for _, s := range selectors {
			for t := range gone {
				if strings.HasPrefix(t, s) && s != t {
					return nil, errUnsafeRemoval
				}
			}
			if gone[s] {
				matches++
			}
		}
		if matches == 0 {
			bs = append(bs, v)
			continue
		}
		if matches != len(selectors) || !strings.HasPrefix(tag, "pool-selector-") {
			return nil, errUnsafeRemoval
		}
		bal[tag] = true
	}
	if len(bal) > 0 {
		if len(bs) > 0 {
			routing["balancers"] = bs
		} else {
			delete(routing, "balancers")
		}
	}
	rules := []any{}
	for _, v := range sliceAny(routing["rules"]) {
		r, _ := v.(map[string]any)
		vr := stringVal(r["vlessRoute"])
		if !bal[stringVal(r["balancerTag"])] && !gone[stringVal(r["outboundTag"])] {
			rules = append(rules, v)
			continue
		}
		// An unrelated rule referencing the same target must not be severed.
		id, _ := strconv.Atoi(vr)
		if vr != "" && vr != strconv.Itoa(flowVlessRouteID(flow)) && (id < 50000 || id >= 59999) {
			return nil, errUnsafeRemoval
		}
		if vr == "" {
			if len(sliceStrings(r["inboundTag"])) != 1 || r["network"] != "tcp,udp" || len(r) != 4 {
				return nil, errUnsafeRemoval
			}
			// Preserve the catch-all's fail-closed behavior on shared listeners.
			block := ""
			for _, o := range keep {
				ob, _ := o.(map[string]any)
				if ob["protocol"] == "blackhole" {
					block = stringVal(ob["tag"])
					break
				}
			}
			if block == "" {
				return nil, errUnsafeRemoval
			}
			delete(r, "balancerTag")
			r["outboundTag"] = block
			rules = append(rules, r)
		}
	}
	routing["rules"] = rules
	for _, key := range []string{"burstObservatory", "observatory"} {
		obs, _ := next[key].(map[string]any)
		if obs == nil {
			continue
		}
		tags := sliceStrings(obs["subjectSelector"])
		left := slices.DeleteFunc(tags, func(t string) bool { return gone[t] })
		if len(left) == len(tags) {
			continue
		}
		if len(left) == 0 {
			delete(next, key)
		} else {
			obs["subjectSelector"] = left
		}
	}
	raw, _ := json.Marshal(next)
	if strings.Contains(string(raw), vless) {
		return nil, errUnsafeRemoval
	}
	for tag := range gone {
		if strings.Contains(string(raw), `"`+tag+`"`) {
			return nil, errUnsafeRemoval
		}
	}
	for tag := range bal {
		if strings.Contains(string(raw), `"`+tag+`"`) {
			return nil, errUnsafeRemoval
		}
	}
	return next, nil
}

func (p *removalPlan) inspectProfiles(ctx context.Context, idx flowResourceIndex, vless string) error {
	m := &p.manifest
	p.edits = map[string]map[string]any{}
	for id, active := range idx.entry {
		profile, e := p.client.getConfigProfile(ctx, id)
		if e != nil {
			if !active && strings.HasPrefix(e.Error(), "HTTP 404 GET /config-profiles/") {
				continue
			}
			return errRemovalRemote
		}
		if profile.UUID != id || profile.Config == nil {
			return errUnsafeRemoval
		}
		next, e := pruneEntry(profile.Config, m.Flow, vless)
		if e != nil {
			return e
		}
		if next == nil {
			continue
		}
		hash := removalHash(profile.Config)
		if !isAxottleEntryProfileName(profile.Name) || p.Resuming && m.Profiles[id] != hash {
			return errUnsafeRemoval
		}
		p.edits[id] = next
		m.Profiles[id] = hash
		p.Profiles = append(p.Profiles, removalItem{id, profile.Name, hash})
	}
	sortRemoval(p.Profiles)
	return nil
}
