package xraycfg

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/netip"
	"regexp"
	"strings"
	"unicode/utf8"
)

const MaxSubscriptionBytes = 8 << 20

var errSubscription = errors.New("не удалось однозначно прочитать профили Xray")

// encoding/json normally merges duplicate members. That could turn a mixed
// destination into a seemingly safe one. Have inspection and conversion
// reject the same ambiguous documents, including case aliases and escaped keys.
type profileReader struct {
	*json.Decoder
	budget int
}

func (r *profileReader) value(depth int) (any, error) {
	r.budget--
	if depth > 64 || r.budget < 0 {
		return nil, errSubscription
	}
	t, err := r.Token()
	if err != nil {
		return nil, errSubscription
	}
	var result any
	switch t {
	case json.Delim('{'):
		m := map[string]any{}
		seen := map[string]bool{}
		for r.More() {
			key, err := r.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return nil, errSubscription
			}
			k := strings.ToUpper(name)
			if seen[k] {
				return nil, errSubscription
			}
			seen[k] = true
			v, err := r.value(depth + 1)
			if err != nil {
				return nil, err
			}
			m[name] = v
		}
		result = m
	case json.Delim('['):
		a := []any{}
		for r.More() {
			v, err := r.value(depth + 1)
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		result = a
	default:
		return t, nil
	}
	if _, err := r.Token(); err != nil {
		return nil, errSubscription
	}
	return result, nil
}

func readProfiles(data []byte, exact bool) ([]map[string]any, error) {
	if len(data) > MaxSubscriptionBytes || !utf8.Valid(data) {
		return nil, errSubscription
	}
	r := profileReader{json.NewDecoder(bytes.NewReader(data)), 256 << 10}
	if exact {
		r.UseNumber()
	}
	root, err := r.value(0)
	if err != nil {
		return nil, errSubscription
	}
	if _, err = r.Token(); err != io.EOF {
		return nil, errSubscription
	}
	list, ok := root.([]any)
	if !ok {
		list = []any{root}
	}
	if len(list) == 0 || len(list) > 64 {
		return nil, errSubscription
	}
	profiles := make([]map[string]any, len(list))
	for i, item := range list {
		doc, ok := item.(map[string]any)
		if !ok {
			return nil, errSubscription
		}
		profiles[i] = doc
	}
	return profiles, nil
}

// ReadProfiles uses the same numeric representation as the Remnawave API
// decoder so that a structural comparison against the catalog is meaningful.
func ReadProfiles(data []byte) ([]map[string]any, error) {
	return readProfiles(data, false)
}

var managedClientTag = regexp.MustCompile(`^(proxy|AXO_[A-Z0-9-]{1,32}_(AI_)?[DR]_(-[0-9]+)?)$`)
var routeID = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func HasDirectRules(profile map[string]any) bool {
	routing, _ := profile["routing"].(map[string]any)
	rules, _ := routing["rules"].([]any)
	for _, raw := range rules {
		r, _ := raw.(map[string]any)
		tag, _ := r["ruleTag"].(string)
		if strings.HasPrefix(tag, "AXO-GEO-") {
			return true
		}
	}
	return false
}

// FlatSubscription prepares a separate copy of a managed XRAY_JSON response.
// Only the documented single-peer, single-account Remnawave VLESS layout is
// convertible. Never return a partially converted subscription. No address
// is resolved, no config is executed and no account data goes into errors.
func FlatSubscription(data []byte) ([]byte, int, error) {
	profiles, err := readProfiles(data, true)
	if err != nil {
		return nil, 0, err
	}
	changed, routes := 0, 0
	for _, profile := range profiles {
		outputs, _ := profile["outbounds"].([]any)
		if len(outputs) == 0 || len(outputs) > 128 || profile["remnawave"] != nil {
			return nil, 0, errSubscription
		}
		seen := map[string]bool{}
		before := routes
		for _, raw := range outputs {
			out, _ := raw.(map[string]any)
			tag, _ := out["tag"].(string)
			if tag == "" || seen[tag] {
				return nil, 0, errSubscription
			}
			seen[tag] = true
			switch out["protocol"] {
			case "freedom", "blackhole", "loopback", "dns":
				continue
			case "vless", "hysteria":
			default:
				return nil, 0, errSubscription
			}
			routes++
			if !managedClientTag.MatchString(tag) || tag == "proxy" && !HasDirectRules(profile) || routes > 512 {
				return nil, 0, errSubscription
			}
			original, err := Project(out)
			if err != nil {
				return nil, 0, err
			}
			addr, _ := netip.ParseAddr(original.address)
			if addr.Unmap().IsUnspecified() || !routeID.MatchString(original.id) {
				return nil, 0, errSubscription
			}
			if !original.legacy {
				continue
			}
			settings := out["settings"].(map[string]any)
			flat, err := Single("vless", settings)
			if err != nil || len(settings) != 1 {
				return nil, 0, errAmbiguous
			}
			for key := range flat {
				switch key {
				case "address", "port", "id", "flow", "encryption":
				default:
					return nil, 0, errAmbiguous
				}
			}
			modern := maps.Clone(out)
			modern["settings"] = flat
			projected, err := Project(modern)
			if err != nil || projected.legacy || len(projected.Differences(original)) != 0 {
				return nil, 0, errAmbiguous
			}
			out["settings"] = flat
			changed++
		}
		if routes == before {
			return nil, 0, errSubscription
		}
	}
	if changed == 0 {
		return data, 0, nil
	}
	var result any = profiles
	if bytes.TrimSpace(data)[0] == '{' {
		result = profiles[0]
	}
	encoded, err := json.Marshal(result)
	if err != nil || len(encoded) > MaxSubscriptionBytes {
		return nil, 0, errSubscription
	}
	return encoded, changed, nil
}
