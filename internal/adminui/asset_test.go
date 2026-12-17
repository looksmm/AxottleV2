package adminui

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestScriptNegotiatesRepresentation(t *testing.T) {
	data := bytes.Repeat([]byte("test();\n"), 1100)
	handler := Script(data)
	run := func(method, encoding, tag, part string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/test.js", nil)
		req.Header.Set("Accept-Encoding", encoding)
		req.Header.Set("If-None-Match", tag)
		req.Header.Set("Range", part)
		out := httptest.NewRecorder()
		handler(out, req)
		if out.Code != status {
			t.Fatalf("%s %s %s: got %d", method, encoding, part, out.Code)
		}
		return out
	}
	plain := run("GET", "gzip;q=0", "", "", 200)
	zipped := run("GET", "gzip", "", "", 200)
	tag := zipped.Header().Get("ETag")
	if tag == "" || tag == plain.Header().Get("ETag") || zipped.Header().Get("Content-Encoding") != "gzip" || zipped.Header().Get("Vary") != "Accept-Encoding" || zipped.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("headers: %v", zipped.Header())
	}
	reader, err := gzip.NewReader(zipped.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	got, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(got, data) || !bytes.Equal(plain.Body.Bytes(), data) {
		t.Fatal("incorrect content")
	}
	if run("GET", "gzip", tag, "", 304).Body.Len() != 0 || run("HEAD", "", "", "", 200).Body.Len() != 0 {
		t.Fatal("unexpected body")
	}
	if part := run("GET", "gzip", "", "bytes=0-3", http.StatusPartialContent); part.Body.String() != "test" || part.Header().Get("Content-Encoding") != "" {
		t.Fatal("incorrect byte range")
	}
	run("POST", "", "", "", 405)
}
