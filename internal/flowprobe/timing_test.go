package flowprobe

import (
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"testing"
	"time"
)

func TestTraceStages(t *testing.T) {
	start := time.Now()
	finish := start.Add(12 * time.Second)
	tr := requestTrace{start: start}
	v := tr.snapshot(false, finish, false)
	if v.Family != "ipv4" || v.Phase != "connect" || v.Connect != 12000 || v.TLS != nil || v.Response != nil {
		t.Fatal(v)
	}
	tr.handshake = start.Add(time.Millisecond)
	tr.client().TLSHandshakeDone(tls.ConnectionState{}, errors.New("certificate"))
	v = tr.snapshot(true, finish, false)
	if v.Family != "ipv6" || v.Phase != "tls" || v.Connect != 1 || *v.TLS != 11999 || v.Response != nil {
		t.Fatal(v)
	}
	tr.secure = start.Add(100 * time.Millisecond)
	v = tr.snapshot(true, finish, false)
	if v.Phase != "response" || *v.TLS != 99 || *v.Response != 11900 {
		t.Fatal(v)
	}
	if tr.snapshot(true, finish, true).Phase != "complete" {
		t.Fatal("missing response")
	}
	// A trace hook may arrive after the request deadline.
	tr.handshake = finish.Add(time.Millisecond)
	if tr.snapshot(false, finish, false).Phase != "connect" {
		t.Fatal("counted late handshake")
	}
}

func TestTraceLocalHTTPS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer srv.Close()
	tr := &requestTrace{start: time.Now()}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(t.Context(), tr.client()), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	end := time.Now()
	v := tr.snapshot(false, end, true)
	if v.TLS == nil || v.Response == nil || v.Connect < 0 || *v.TLS < 0 || *v.Response < 0 || v.Connect+*v.TLS+*v.Response > end.Sub(tr.start).Milliseconds() {
		t.Fatalf("inconsistent trace %+v", v)
	}
}
