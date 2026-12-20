package staticui

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"strings"

	"golang.org/x/net/html"
)

// scriptPolicy allows Next.js hydration scripts from this exact static export.
// Compute the policy from trusted HTML once, before gzip or range selection.
func scriptPolicy(body []byte) string {
	var policy strings.Builder
	policy.WriteString("script-src 'self'")
	seen := make(map[[sha256.Size]byte]bool)
	tokens := html.NewTokenizer(bytes.NewReader(body))
	inline := false
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			return policy.String()
		case html.StartTagToken:
			tag, more := tokens.TagName()
			inline = string(tag) == "script"
			for inline && more {
				var key []byte
				key, _, more = tokens.TagAttr()
				if string(key) == "src" {
					inline = false
				}
			}
		case html.EndTagToken:
			inline = false
		case html.TextToken:
			if inline {
				sum := sha256.Sum256(tokens.Text())
				if !seen[sum] {
					seen[sum] = true
					policy.WriteString(" 'sha256-")
					policy.WriteString(base64.StdEncoding.EncodeToString(sum[:]))
					policy.WriteByte('\'')
				}
			}
		}
	}
}
