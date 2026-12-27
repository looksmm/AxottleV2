package flowtools

import (
	"slices"
	"strings"

	"github.com/looksmm/AxottleV2/internal/geoassets"
)

// The legacy Flow preset used google.com as its Gemini trigger. Never copy
// the server's broad Google/Psiphon dispatch selectors into the AI pool.
func clientAIDomains(domains []string) []string {
	clientGeminiDomains := geoassets.ClientGeminiDomains()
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
