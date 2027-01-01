package flowprobe

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2/internal/xraytest"
)

// Test-only responders. They do not reflect input, contact a backend or
// register routes on Core. Every run gets two independent synthetic bodies.
type transferFixture struct {
	origin, app *httptest.Server
	up, down    []byte
	page        atomic.Int32
}

func newTransfer(t *testing.T) *transferFixture {
	t.Helper()
	f := &transferFixture{up: make([]byte, 256<<10), down: make([]byte, 512<<10)}
	rand.Read(f.up)
	rand.Read(f.down)
	f.page.Store(200)
	f.origin = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(int(f.page.Load())); fmt.Fprint(w, "site") }))
	f.origin.EnableHTTP2 = true
	// REALITY can speculatively open and abort multiple target handshakes.
	// The measured result is the verified application transfer below.
	f.origin.Config.ErrorLog = log.New(io.Discard, "", 0)
	f.origin.StartTLS()
	t.Cleanup(f.origin.Close)
	f.app = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ping":
			w.WriteHeader(204)
		case "/download":
			_, _ = w.Write(f.down)
		case "/duplex":
			// A buffered request cannot complete this exchange. The client
			// needs the first reply before sending the rest of the upload.
			ctrl := http.NewResponseController(w)
			if r.ProtoMajor == 1 && ctrl.EnableFullDuplex() != nil {
				w.WriteHeader(500)
				return
			}
			half := len(f.up) / 2
			buf := make([]byte, half)
			if _, err := io.ReadFull(r.Body, buf); err != nil || !bytes.Equal(buf, f.up[:half]) {
				w.WriteHeader(400)
				return
			}
			digest := sha256.Sum256(buf)
			if _, err := w.Write(digest[:]); err != nil || ctrl.Flush() != nil {
				return
			}
			tail, err := io.ReadAll(io.LimitReader(r.Body, int64(half+1)))
			if err == nil && bytes.Equal(tail, f.up[half:]) {
				_, _ = w.Write(f.down)
			}
		case "/upload", "/both":
			body, err := io.ReadAll(io.LimitReader(r.Body, int64(len(f.up))+1))
			if err != nil || !bytes.Equal(body, f.up) {
				w.WriteHeader(400)
				return
			}
			if r.URL.Path == "/both" {
				_, _ = w.Write(f.down)
				return
			}
			fmt.Fprintf(w, "%x", sha256.Sum256(body))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.app.Close)
	return f
}

func (f *transferFixture) exchange(c *http.Client, path string) error {
	method, code := http.MethodGet, 200
	var body io.Reader
	want := f.down
	switch path {
	case "/upload", "/both":
		method, body = http.MethodPost, bytes.NewReader(f.up)
		if path == "/upload" {
			want = fmt.Appendf(nil, "%x", sha256.Sum256(f.up))
		}
	case "/ping":
		code, want = 204, nil
	}
	req, err := http.NewRequest(method, f.app.URL+path, body)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(io.LimitReader(resp.Body, int64(len(want))+1))
	if err != nil {
		return err
	}
	if resp.StatusCode != code || !bytes.Equal(got, want) {
		return errors.New("wrong response status, bytes or digest")
	}
	return nil
}

func (f *transferFixture) duplex(ctx context.Context, c *http.Client) error {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	r, w := io.Pipe()
	defer r.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.app.URL+"/duplex", r)
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(f.up))
	half := len(f.up) / 2
	ack := make(chan struct{})
	go func() {
		defer w.Close()
		if _, err := w.Write(f.up[:half]); err != nil {
			return
		}
		select {
		case <-ctx.Done():
		case <-ack:
			_, _ = w.Write(f.up[half:])
		}
	}()
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var got [sha256.Size]byte
	if _, err := io.ReadFull(res.Body, got[:]); err != nil {
		return err
	}
	if res.StatusCode != 200 || got != sha256.Sum256(f.up[:half]) {
		return errors.New("duplex acknowledgement mismatch")
	}
	close(ack)
	body, err := io.ReadAll(io.LimitReader(res.Body, int64(len(f.down)+1)))
	if err != nil {
		return err
	}
	if !bytes.Equal(body, f.down) {
		return errors.New("duplex response mismatch")
	}
	return nil
}

func TestXrayTransferAndRecovery(t *testing.T) {
	xraytest.Binary(t)
	for _, c := range []labCase{
		rawLab("reality"), rawLab("tls"),
		{network: "grpc", security: "reality"}, {network: "grpc", security: "tls"},
		{network: "ws", security: "tls"},
		{network: "xhttp", security: "reality", mode: "auto"},
		{network: "xhttp", security: "tls", mode: "auto"},
		{network: "xhttp", security: "tls", mode: "stream-up"},
		{network: "xhttp", security: "reality", mode: "packet-up"},
		{network: "xhttp", security: "tls", mode: "stream-one"},
	} {
		name := c.network + "-" + c.security
		if c.mode != "" {
			name += "-" + c.mode
		}
		t.Run(name, func(t *testing.T) {
			f := newTransfer(t)
			p := startLab(t, c, f.origin, f.app)
			for i, path := range []string{"/ping", "/upload", "/download", "/both", "/ping"} {
				start := time.Now()
				if err := f.exchange(p.client, path); err != nil {
					t.Fatalf("step %d %s, TCP links opened %d: %v", i+1, path, p.xray.Opens(), err)
				}
				t.Logf("%s %d ms, TCP links opened %d", path, time.Since(start).Milliseconds(), p.xray.Opens())
			}
			if err := f.duplex(t.Context(), p.client); err != nil {
				t.Fatal("duplex exchange", err)
			}
			before := p.xray.Opens()
			if before == 0 {
				t.Fatal("bypassed client link")
			}
			p.xray.Cut()
			quick := *p.client
			quick.Timeout = 600 * time.Millisecond
			if f.exchange(&quick, "/ping") == nil {
				t.Fatal("served during path loss")
			}
			p.xray.Restore()
			start := time.Now()
			labCheck(t, f.exchange(p.client, "/both"))
			if p.xray.Opens() <= before {
				t.Fatal("missing fresh connection")
			}
			t.Logf("reconnected and verified both bodies in %d ms", time.Since(start).Milliseconds())
		})
	}
}

func TestXrayOriginIsolation(t *testing.T) {
	xraytest.Binary(t)
	for _, c := range []labCase{rawLab("reality"), {network: "xhttp", security: "reality", mode: "auto"}} {
		t.Run(c.network, func(t *testing.T) {
			f := newTransfer(t)
			f.page.Store(503)
			resp, err := f.origin.Client().Get(f.origin.URL)
			labCheck(t, err)
			resp.Body.Close()
			if resp.StatusCode != 503 {
				t.Fatal("no site failure")
			}
			p := startLab(t, c, f.origin, f.app)
			labCheck(t, f.exchange(p.client, "/ping"))
			if p.site.Opens() == 0 {
				t.Fatal("did not use local TLS target")
			}
			p.site.Cut()
			quick := *p.client
			quick.Timeout = time.Second
			before := p.xray.Opens()
			warm := f.exchange(&quick, "/ping")
			t.Logf("after loss of local TLS, next request passed %t, reused connection %t", warm == nil, p.xray.Opens() == before)
			if c.network == "raw" && warm == nil {
				t.Fatal("new RAW connection accepted without TLS target")
			}
			p.xray.Cut()
			p.xray.Restore()
			if f.exchange(&quick, "/ping") == nil {
				t.Fatal("new handshake passed with local TLS down")
			}
			p.site.Restore()
			labCheck(t, f.exchange(p.client, "/ping"))
		})
	}
}

func TestXrayUDP443(t *testing.T) {
	xraytest.Binary(t)
	for _, c := range []labCase{{network: "raw", security: "tls"}, rawLab("tls")} {
		t.Run("flow="+c.flow, func(t *testing.T) {
			f := newTransfer(t)
			p := startLab(t, c, f.origin, f.app)
			labCheck(t, f.exchange(p.client, "/ping"))
			conn, err := net.Dial("udp4", labAddr(p.udpIn))
			labCheck(t, err)
			defer conn.Close()
			marker := rand.Text()
			_, err = io.WriteString(conn, marker)
			labCheck(t, err)
			labCheck(t, p.udpSink.SetReadDeadline(time.Now().Add(1500*time.Millisecond)))
			var b [128]byte
			n, _, err := p.udpSink.ReadFromUDP(b[:])
			if c.flow == "" {
				if err != nil || string(b[:n]) != marker {
					t.Fatal("UDP control", err)
				}
			} else if !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatal("unexpected Vision UDP/443 result", n, err)
			}
		})
	}
}

func TestXrayMobileIdle(t *testing.T) {
	if os.Getenv("AXOTTLE_TEST_XRAY_IDLE") != "1" {
		t.Skip("long loopback test, enable AXOTTLE_TEST_XRAY_IDLE=1")
	}
	xraytest.Binary(t)
	f := newTransfer(t)
	p := startLab(t, labCase{network: "xhttp", security: "reality", mode: "auto"}, f.origin, f.app)
	labCheck(t, f.exchange(p.client, "/ping"))
	before := p.xray.Opens()
	select {
	case <-time.After(305 * time.Second):
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	start := time.Now()
	labCheck(t, f.exchange(p.client, "/both"))
	if p.xray.Opens() <= before {
		t.Fatal("expired XMUX connection reused")
	}
	t.Logf("idle 305s, opened fresh connection and verified both bodies in %d ms", time.Since(start).Milliseconds())
}
