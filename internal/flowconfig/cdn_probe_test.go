package flowconfig

import (
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHomePageTransfer(t *testing.T) {
	const page = "<title>Веб-сайт</title><main>Работает</main>"
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"gzip", page, 200},
		{"redirect", "", 302},
		{"unavailable", page, 503},
		{"large", strings.Repeat("x", 512*1024+1), 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/" || r.Method != "GET" {
					t.Error("unexpected request")
				}
				if tc.status == 302 {
					w.Header().Set("Location", "/other")
				}
				w.Header().Set("Content-Encoding", "gzip")
				w.WriteHeader(tc.status)
				gz := gzip.NewWriter(w)
				defer gz.Close()
				fmt.Fprint(gz, tc.body)
			}))
			defer server.Close()
			data, err := fetchCDNPage(t.Context(), strings.TrimPrefix(server.URL, "https://"), server.Client().Transport)
			if tc.name == "gzip" {
				if err != nil || string(data) != page {
					t.Fatal("gzip response", err)
				}
			} else if err == nil || data != nil {
				t.Fatal("unexpected success")
			}
		})
	}
}
