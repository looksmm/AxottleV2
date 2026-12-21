package paneltraffic

import (
	"bufio"
	"io"
	"log"
	"net"
	"net/http"
	"sync/atomic"
)

// Count consumed payload bytes instead of trusting Content-Length. The
// transport can continue reading a proxied request while sending its response.
type bodyCounter struct {
	io.ReadCloser
	read atomic.Int64
}

func (b *bodyCounter) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.read.Add(int64(n))
	return n, err
}

type response struct {
	http.ResponseWriter
	sent   int64
	status int
}

func (w *response) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *response) WriteHeader(code int) {
	if w.status == 0 && (code >= 200 || code == http.StatusSwitchingProtocols) {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *response) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(p)
	w.sent += int64(n)
	return n, err
}
func (w *response) FlushError() error {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}
func (w *response) Flush() { _ = w.FlushError() }
func (w *response) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

// Serve wraps the original request and its validated proxy copy in one budget.
// Both routes observe the same body and the same accounting on early return.
func (m *Monitor) Serve(w http.ResponseWriter, r, proxy *http.Request, next func(http.ResponseWriter, *http.Request, *http.Request)) {
	if m == nil {
		next(w, r, proxy)
		return
	}
	g := classify(r.URL.Path)
	s, decision := m.begin(m.sourceKey(proxy.RemoteAddr), g)
	head := requestSize(r)
	out := &response{ResponseWriter: w}
	var body *bodyCounter
	if r.Body != nil && r.Body != http.NoBody {
		body = &bodyCounter{ReadCloser: r.Body}
		r = r.WithContext(r.Context())
		r.Body = body
		proxy.Body = body
	}
	complete := false
	defer func() {
		var read int64
		if body != nil {
			read = body.read.Load()
		}
		code := out.status
		// An abort after sending a final status cannot change that status.
		if !complete && code == 0 {
			code = http.StatusInternalServerError
		}
		if m.finish(s, g, decision, code, head+read, out.sent) {
			log.Printf("panel_http_limit group=%s status=429", policies[g].name)
		}
	}()
	if decision != admitted {
		out.Header().Set("Cache-Control", "no-store")
		out.Header().Set("Retry-After", "1")
		out.Header().Set("Content-Type", "application/json; charset=utf-8")
		out.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(out, `{"error":"Слишком много запросов. Повторите позже.","code":"rate_limited"}`)
	} else if r.URL.Path == "/api/v1/auth/login" && r.ContentLength > 16<<10 {
		out.Header().Set("Cache-Control", "no-store")
		out.Header().Set("Content-Type", "application/json; charset=utf-8")
		out.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = io.WriteString(out, `{"error":"Слишком большой запрос входа.","code":"payload_too_large"}`)
	} else {
		next(out, r, proxy)
	}
	complete = true
}

// Estimate decoded HTTP request bytes, including GETs. Never store any
// individual field. HTTP/2 header compression and TLS framing are not visible.
func requestSize(r *http.Request) int64 {
	n := len(r.Method) + len(r.RequestURI) + len(r.Proto) + 6
	if r.Host != "" {
		n += len(r.Host) + 8
	}
	for key, list := range r.Header {
		for _, v := range list {
			n += len(key) + len(v) + 4
		}
	}
	return int64(n)
}
