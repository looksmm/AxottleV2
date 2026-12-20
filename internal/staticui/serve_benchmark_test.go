package staticui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func BenchmarkFlightNavigation(b *testing.B) {
	template := "0:[\"placeholder\",\"placeholder\"]\n" + strings.Repeat("1:[\"$\",\"div\",null,{\"children\":\"tab\"}]\n", 512)
	handler := NewHandler(fstest.MapFS{"new/nodes/placeholder.txt": {Data: []byte(template)}})
	for _, encoding := range []string{"identity", "gzip"} {
		b.Run(encoding, func(b *testing.B) {
			req := httptest.NewRequest(http.MethodGet, "/new/nodes/example.txt", nil)
			req.Header.Set("RSC", "1")
			req.Header.Set("Accept-Encoding", encoding)
			b.ReportAllocs()
			for b.Loop() {
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					b.Fatal(rec.Code)
				}
			}
		})
	}
}
