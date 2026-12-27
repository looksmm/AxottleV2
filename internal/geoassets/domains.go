package geoassets

import (
	"regexp"
	"slices"
	"strings"
)

// A domain: selector includes the apex and its descendants. A full:
// selector matches just the apex. Leave regexes, file groups and untyped
// Xray matchers opaque, including their case and order.
func compactDomains(values []string) []string {
	suffixes := make(map[string]bool)
	for _, v := range values {
		if name, ok := strings.CutPrefix(strings.ToLower(v), "domain:"); ok && name != "" {
			suffixes[name] = true
		}
	}
	seen := make(map[string]bool)
	out := make([]string, 0, len(values))
	for _, v := range values {
		key := v
		kind, name, _ := strings.Cut(strings.ToLower(v), ":")
		if kind == "domain" || kind == "full" {
			key = kind + ":" + name
			if (kind == "full" && suffixes[name]) || hasParent(name, suffixes) {
				continue
			}
		}
		if v != "" && !seen[key] {
			out = append(out, v)
			seen[key] = true
		}
	}
	return out
}

func hasParent(name string, suffixes map[string]bool) bool {
	for {
		_, parent, ok := strings.Cut(name, ".")
		if !ok {
			return false
		}
		if suffixes[parent] {
			return true
		}
		name = parent
	}
}

// ClientAISelectors also upgrades the old generated Gemini list during
// template sync. Never remove the only selector from a custom domain pool.
func ClientAISelectors(domains []string) []string {
	if slices.Contains(domains, "domain:gemini.google.com") {
		domains = restoreGeminiPreset(domains)
		domains = slices.DeleteFunc(slices.Clone(domains), func(d string) bool {
			switch strings.ToLower(d) {
			case "domain:google.com", "domain:gstatic.com", "domain:googleapis.com", "domain:googleusercontent.com", "domain:ggpht.com":
				return true
			}
			return false
		})
	}
	return compactDomains(domains)
}

var russianZone = regexp.MustCompile(strings.TrimPrefix(RussianZones, "regexp:"))

// coversDomain compares full: and domain: selectors on DNS label boundaries.
// Membership of opaque GeoSite files cannot be inferred from their names.
func coversDomain(outer, inner string) bool {
	kind, name, _ := strings.Cut(inner, ":")
	if kind != "domain" && kind != "full" {
		return false
	}
	if outer == RussianZones {
		return russianZone.MatchString(name)
	}
	suffix, ok := strings.CutPrefix(outer, "domain:")
	return outer == inner || ok && (name == suffix || strings.HasSuffix(name, "."+suffix))
}

// Keep only the intersection of AI and Direct. Explicit Proxy selectors
// are retained separately, including GeoSite groups.
func dnsExceptions(ai, direct []string) []string {
	var exceptions []string
	for _, a := range ai {
		name := strings.ToLower(a)
		for _, d := range direct {
			if coversDomain(d, name) {
				exceptions = append(exceptions, a)
				break
			}
			if coversDomain(name, d) {
				exceptions = append(exceptions, d)
			}
		}
	}
	return exceptions
}

func domainList(raw any) ([]string, bool) {
	switch values := raw.(type) {
	case []string:
		return values, true
	case []any:
		domains := make([]string, len(values))
		for i, v := range values {
			name, ok := v.(string)
			if !ok {
				return nil, false
			}
			domains[i] = name
		}
		return domains, true
	}
	return nil, false
}
