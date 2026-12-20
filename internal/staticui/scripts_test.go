package staticui

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestScriptPolicyForStaticHTML(t *testing.T) {
	const code = "  window.start(1 < 2)\n"
	const document = "<script>" + code + "</script><SCRIPT>" + code + "</SCRIPT>" +
		"<script src='/app.js'>ignored()</script><p>not a script</p>"
	digest := sha256.Sum256([]byte(code))
	want := "script-src 'self' 'sha256-" + base64.StdEncoding.EncodeToString(digest[:]) + "'"
	if got := scriptPolicy([]byte(document)); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := scriptPolicy([]byte("<h1>ok</h1>")); got != "script-src 'self'" {
		t.Fatal(got)
	}
	h := NewHandler(fstest.MapFS{"index.html": {Data: []byte(document + strings.Repeat("x", 1024))}})
	for _, encoding := range []string{"identity", "gzip"} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Accept-Encoding", encoding)
		w := httptest.NewRecorder()
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		h.ServeHTTP(w, r)
		policies := w.Header().Values("Content-Security-Policy")
		if len(policies) != 2 || policies[0] != "frame-ancestors 'none'" || policies[1] != want {
			t.Fatalf("%s: %q", encoding, policies)
		}
	}
}
