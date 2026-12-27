package geoassets

import (
	"slices"
	"testing"
)

func TestClientGeminiLegacyPresets(t *testing.T) {
	const bot = "full:waa-pa.clients6.google.com"
	legacy := []string{"domain:www.google.com", "domain:accounts.google.com", "domain:consent.google.com",
		"domain:waa-pa.clients6.google.com", "domain:ogs.google.com", "domain:www.gstatic.com", "domain:accounts.gstatic.com"}
	want := append([]string{"domain:elevenlabs.io"}, ClientGeminiDomains()...)
	if len(want) != 59 || !slices.Contains(want, bot) {
		t.Fatal("unexpected portable selectors")
	}
	// Reproduce both the published template and the subsequently compacted
	// group where the domain: form already absorbed the exact BotGuard rule.
	original := slices.DeleteFunc(ClientGeminiDomains(), func(d string) bool { return d == bot })
	previous := append(slices.Clone(original), legacy...)
	previous = append(previous, "domain:elevenlabs.io", "domain:google.com", "domain:gstatic.com", "domain:googleapis.com", "domain:googleusercontent.com", "domain:ggpht.com", "domain:ai.google.dev", "full:proactivebackend-pa.googleapis.com", bot)
	compacted := append(slices.Clone(legacy), "domain:elevenlabs.io")
	compacted = append(compacted, original...)
	if len(previous) != 73 || len(compacted) != 65 {
		t.Fatal("incorrect regression inputs")
	}
	for _, src := range [][]string{previous, compacted, want} {
		before := slices.Clone(src)
		if got := ClientAISelectors(src); !slices.Equal(got, want) || !slices.Equal(src, before) {
			t.Fatalf("migration from %d selectors: %v", len(src), got)
		}
	}
	partial := append([]string{"domain:accounts.google.com", "domain:www.gstatic.com"}, want...)
	if !slices.Equal(ClientAISelectors(partial), partial) || !slices.Equal(ClientAISelectors(legacy), legacy) {
		t.Fatal("removed unrelated manual selectors")
	}
	extra := []string{"full:accounts.google.com", "domain:customer.test", "regexp:custom"}
	if !slices.Equal(ClientAISelectors(append(slices.Clone(compacted), extra...)), append([]string{"domain:elevenlabs.io", "full:accounts.google.com", "domain:customer.test", "regexp:custom"}, want[1:]...)) {
		t.Fatal("unrelated AI selectors changed")
	}
}
