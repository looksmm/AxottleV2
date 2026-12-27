package flowtools

import (
	"slices"
	"strings"

	"github.com/looksmm/AxottleV2/internal/geoassets"
)

// The legacy Flow preset used google.com as its Gemini trigger. Never copy
// the server's broad Google/Psiphon dispatch selectors into the AI pool.
func clientAIDomains(domains []string) []string {
	var expanded []string
	gemini := false
	for _, raw := range domains {
		d := strings.TrimSpace(raw)
		key := strings.ToLower(d)
		if key == "geosite:google-gemini" {
			gemini = true
			continue
		}
		if key == "domain:google.com" || slices.Contains(clientGeminiDomains, key) {
			gemini = true
		}
		expanded = append(expanded, d)
	}
	if gemini {
		expanded = append(expanded, clientGeminiDomains...)
	}
	return geoassets.ClientAISelectors(expanded)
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
