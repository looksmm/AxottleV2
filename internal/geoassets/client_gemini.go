package geoassets

import (
	"slices"
	"strings"
)

// ClientGeminiDomains returns the ordered selectors shared by the client
// compiler and GeoAssets synchronization. Callers may extend their copy.
func ClientGeminiDomains() []string { return slices.Clone(clientGeminiDomains) }

// The old preset supplied these seven suffixes together. Never infer
// ownership from one Google domain or from the name of the AI balancer.
var legacyGoogleSelectors = []string{
	"domain:www.google.com", "domain:accounts.google.com",
	"domain:consent.google.com", "domain:ogs.google.com",
	"domain:www.gstatic.com", "domain:accounts.gstatic.com",
	"domain:waa-pa.clients6.google.com",
}

// Match the complete generated group, including the 1.26.12 variant in
// which suffix deduplication already absorbed the exact BotGuard match.
func restoreGeminiPreset(domains []string) []string {
	if len(domains) < len(legacyGoogleSelectors)+len(clientGeminiDomains)-1 {
		return domains
	}
	present := make(map[string]bool, len(domains))
	for _, d := range domains {
		present[strings.ToLower(d)] = true
	}
	for _, d := range legacyGoogleSelectors {
		if !present[d] {
			return domains
		}
	}
	for _, d := range clientGeminiDomains {
		if d != "full:waa-pa.clients6.google.com" && !present[d] {
			return domains
		}
	}
	// Remove only recognized preset entries before ordinary suffix
	// deduplication. Retain selectors supplied by other pools in their order.
	for _, group := range [][]string{legacyGoogleSelectors, clientGeminiDomains} {
		for _, d := range group {
			delete(present, d)
		}
	}
	// These two entries were added together by the old server preset.
	if present["full:proactivebackend-pa.googleapis.com"] {
		delete(present, "domain:ai.google.dev")
	}
	var kept []string
	for _, d := range domains {
		if present[strings.ToLower(d)] {
			kept = append(kept, d)
		}
	}
	return append(kept, clientGeminiDomains...)
}

// GOOGLE-GEMINI from runetfreedom/russia-v2ray-rules-dat, release 202612121847.
// geosite.dat SHA-256: 5f6f61bc675bf2d6f53eb0de73df8c9a79b9d22075f20f0d1d2c4bc2e899ff52.
// Preserve the original full vs. suffix match type for each entry.
var clientGeminiDomains = []string{
	"full:ai.google.dev",
	"full:alkalicore-pa.clients.google.com",
	"full:alkalicore-pa.clients6.google.com",
	"full:alkalimakersuite-pa.clients.google.com",
	"full:alkalimakersuite-pa.clients6.google.com",
	"full:webchannel-alkalimakersuite-pa.clients.google.com",
	"full:webchannel-alkalimakersuite-pa.clients6.google.com",
	"full:geminiweb-pa.clients.google.com",
	"full:geminiweb-pa.clients6.google.com",
	"full:waa-pa.clients6.google.com", // Gemini Web BotGuard
	"full:appsgenaiserver-pa.clients.google.com",
	"full:appsgenaiserver-pa.clients6.google.com",
	"full:appsgenaiserver-pa.googleapis.com",
	"full:cloudaicompanion.googleapis.com",
	"full:cloudcode-pa.googleapis.com",
	"full:daily-cloudcode-pa.googleapis.com",
	"full:notebooklm-pa.googleapis.com",
	"full:notebooklm.googleapis.com",
	"full:aicode.clients.google.com",
	"full:aicode.clients6.google.com",
	"full:antigravity-pa.googleapis.com",
	"full:antigravity.googleapis.com",
	"full:antigravity.static.usercontent.goog",
	"domain:notebook.google",
	"domain:deepmind.google",
	"domain:gemma.ai",
	"domain:antigravity-unleash.goog",
	"domain:antigravity.google",
	"domain:opal.google",
	"domain:generativeai.google",
	"domain:flow.google",
	"domain:ai.studio",
	"domain:labs.google",
	"domain:jules.google",
	"domain:gemini.google",
	"domain:notebooklm.google",
	"domain:deepmind.com",
	"domain:notebook.google.com",
	"domain:aisandbox-pa.googleapis.com",
	"domain:gemini.gstatic.com",
	"domain:gemini.google.com",
	"domain:notebooklm.google.com",
	"domain:bard.google.com",
	"domain:jules.google.com",
	"domain:aistudio.google.com",
	"domain:labs.google.com",
	"domain:makersuite.google.com",
	"domain:flow.google.com",
	"domain:geller-pa.googleapis.com",
	"domain:aicode.googleapis.com",
	"domain:aida.googleapis.com",
	"domain:robinfrontend-pa.googleapis.com",
	"domain:opal.google.com",
	"domain:proactivebackend-pa.googleapis.com",
	"domain:antigravity.google.com",
	"domain:generativelanguage.googleapis.com",
	"domain:stitch.withgoogle.com",
	"domain:labstailwind.pa.googleapis.com",
}
