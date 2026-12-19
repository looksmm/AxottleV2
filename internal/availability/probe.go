// Package availability checks the public HTTPS front of managed nodes.
// The worker never accepts a URL, port, HTTP headers or body from operators.
package availability

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Target struct {
	IP   string `json:"ip"`
	Host string `json:"host"`
}

type Sample struct {
	Code     string `json:"code"`
	DNS      int    `json:"dns_ms,omitempty"`
	TCP      int    `json:"tcp_ms,omitempty"`
	TLS      int    `json:"tls_ms,omitempty"`
	HTTP     int    `json:"http,omitempty"`
	Sent     int    `json:"sent,omitempty"`
	Read     int    `json:"read,omitempty"`
	Hello    bool   `json:"server_hello,omitempty"`
	Elapsed  int    `json:"elapsed_ms,omitempty"`
	Client   string `json:"client,omitempty"`
	Evidence string `json:"evidence,omitempty"`
}

var excluded = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{"0.0.0.0/8", "100.64.0.0/10", "169.254.0.0/16", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/3", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

func public(a netip.Addr) bool {
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.Is4In6() || (a.Is6() && !netip.MustParsePrefix("2000::/3").Contains(a)) {
		return false
	}
	for _, p := range excluded {
		if p.Contains(a) {
			return false
		}
	}
	return true
}
func (t Target) Valid() bool {
	ip, e := netip.ParseAddr(t.IP)
	if e != nil || !public(ip) || len(t.Host) > 253 || !strings.Contains(t.Host, ".") || net.ParseIP(t.Host) != nil {
		return false
	}
	for _, l := range strings.Split(t.Host, ".") {
		if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' || strings.Trim(l, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
			return false
		}
	}
	return true
}

type Observation struct {
	Client string `json:"client"`
	Local  string `json:"local"`
}
type Request struct {
	Transit bool         `json:"cdn_transit,omitempty"`
	Expires int64        `json:"expires"`
	Targets []Target     `json:"targets,omitempty"`
	Socket  *Observation `json:"socket,omitempty"`
}
type Result struct {
	Samples  []Sample `json:"samples,omitempty"`
	Evidence string   `json:"evidence,omitempty"`
}

func (q Request) Execute(ctx context.Context) (Result, error) {
	now := time.Now().Unix()
	if q.Expires < now || q.Expires > now+90 {
		return Result{}, errors.New("expired availability job")
	}
	if q.Socket != nil && len(q.Targets) == 0 && !q.Transit {
		c, e := netip.ParseAddrPort(q.Socket.Client)
		a, err := netip.ParseAddr(q.Socket.Local)
		if e != nil || err != nil || !public(c.Addr()) || !public(a) || c.Port() < 1024 || c.Addr().Is4() != a.Is4() {
			return Result{}, errors.New("invalid observation")
		}
		return Result{Evidence: observe(ctx, c, a)}, nil
	}
	if len(q.Targets) == 0 || len(q.Targets) > 8 || q.Socket != nil {
		return Result{}, errors.New("invalid availability batch")
	}
	seen := map[string]bool{}
	for _, t := range q.Targets {
		if !t.Valid() || seen[t.IP] {
			return Result{}, errors.New("invalid availability target")
		}
		seen[t.IP] = true
	}
	ctx, stop := context.WithTimeout(ctx, 11*time.Second)
	defer stop()
	var wg sync.WaitGroup
	out := Result{Samples: make([]Sample, len(q.Targets))}
	for i, t := range q.Targets {
		wg.Go(func() {
			if q.Transit {
				out.Samples[i] = transitCheck(ctx, t, (&net.Dialer{Timeout: 3 * time.Second}).DialContext)
				return
			}
			out.Samples[i] = Check(ctx, t, nil)
		})
	}
	wg.Wait()
	return out, nil
}

type inspect func(Observation) <-chan string

// This metadata exists only in Core. Agent requests still require a matching
// public A/AAAA record and have no input fields for a port or alternative SNI.
type RelayCheck struct {
	Port       int    `json:"port,omitempty"`
	SNI        string `json:"sni,omitempty"`
	Generation int64  `json:"generation,omitempty"`
}

func (r *RelayCheck) equal(other *RelayCheck) bool {
	return r == other || (r != nil && other != nil && *r == *other)
}

func (n Node) peerEligible() bool { return !n.Paused && n.Relay == nil }

func (n Node) Valid() bool {
	r := n.Relay
	if r == nil {
		return n.Target.Valid()
	}
	ip, e := netip.ParseAddr(n.IP)
	return e == nil && ip.Is4() && r.Generation > 0 && (r.Port == 443 || r.Port >= 1024 && r.Port <= 65535) &&
		(n.Host == "" || n.Target.Valid()) && (Target{IP: n.IP, Host: r.SNI}).Valid()
}

func Check(ctx context.Context, t Target, inspect inspect) Sample {
	return (Node{Target: t}).CheckFront(ctx, inspect)
}

func (n Node) frontEndpoint() (string, Target) {
	t, port := n.Target, 443
	if n.Relay != nil {
		t.Host, port = n.Relay.SNI, n.Relay.Port
	}
	return net.JoinHostPort(n.IP, strconv.Itoa(port)), t
}

func (n Node) CheckFront(ctx context.Context, inspect inspect) (r Sample) {
	if !n.Valid() {
		return Sample{Code: "unsupported"}
	}
	ctx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	start := time.Now()
	defer func() { r.Elapsed = ms(start) }()
	if n.Host != "" {
		dctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		addresses, err := net.DefaultResolver.LookupNetIP(dctx, "ip", n.Host+".")
		cancel()
		if err != nil {
			return Sample{Code: "dns"}
		}
		matched := false
		for _, a := range addresses {
			matched = matched || a.Unmap() == netip.MustParseAddr(n.IP)
		}
		if !matched {
			return Sample{Code: "dns_mismatch"}
		}
		r.DNS = ms(start)
	}
	addr, t := n.frontEndpoint()
	before := time.Now()
	c, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		r.Code = "tcp"
		return
	}
	defer c.Close()
	r.TCP = ms(before)
	return exchange(ctx, c, t, inspect, r, nil)
}

// CheckAssigned probes only a public address from the managed inventory.
// A cascade address need not have an AAAA record. SNI and certificate
// validation still use the node hostname, and the port is fixed.
func CheckAssigned(ctx context.Context, t Target) (r Sample) {
	ip, e := netip.ParseAddr(t.IP)
	if e != nil || !ip.Is6() || !t.Valid() {
		return Sample{Code: "unsupported"}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	start := time.Now()
	defer func() { r.Elapsed = ms(start) }()
	c, e := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp6", net.JoinHostPort(t.IP, "443"))
	if e != nil {
		return Sample{Code: "tcp"}
	}
	defer c.Close()
	return exchange(ctx, c, t, nil, Sample{TCP: ms(start)}, nil)
}
func ms(at time.Time) int { return max(1, int(time.Since(at).Milliseconds())) }

// Count only the handshake on our outgoing socket. The receiving agent sees
// only its kernel's counters for that single established connection.
type wire struct {
	net.Conn
	read, sent int
	first      func()
	header     [6]byte
}

func (w *wire) Write(b []byte) (int, error) {
	n, err := w.Conn.Write(b)
	if n > 0 && w.sent == 0 && w.first != nil {
		w.first()
	}
	w.sent += n
	return n, err
}
func (w *wire) Read(b []byte) (int, error) {
	n, err := w.Conn.Read(b)
	if w.read < len(w.header) {
		copy(w.header[w.read:], b[:n])
	}
	w.read += n
	return n, err
}
func exchange(ctx context.Context, c net.Conn, t Target, inspect inspect, r Sample, roots *x509.CertPool) Sample {
	deadline, _ := ctx.Deadline()
	c.SetDeadline(deadline)
	w := &wire{Conn: c}
	var reply <-chan string
	if inspect != nil {
		w.first = func() {
			r.Client = c.LocalAddr().String()
			reply = inspect(Observation{r.Client, t.IP})
		}
	}
	s := tls.Client(w, &tls.Config{ServerName: t.Host, RootCAs: roots, MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}})
	start := time.Now()
	err := s.HandshakeContext(ctx)
	r.Sent = w.sent
	r.Read = w.read
	r.Hello = w.read >= 6 && w.header[0] == 22 && w.header[5] == 2
	if err != nil {
		var cert *tls.CertificateVerificationError
		var ne net.Error
		switch {
		case errors.As(err, &cert):
			r.Code = "certificate"
		case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout():
			r.Code = "tls_timeout"
		default:
			r.Code = "tls"
		}
		if reply != nil {
			select {
			case r.Evidence = <-reply:
			default:
				r.Evidence = "unknown"
			}
		}
		return r
	}
	r.TLS = ms(start)
	r.Hello = true
	r.Code = "http"
	if _, err = fmt.Fprintf(s, "GET / HTTP/1.1\r\nHost: %s\r\nUser-Agent: Axottle-Health/1\r\nConnection: close\r\n\r\n", t.Host); err != nil {
		return r
	}
	resp, err := http.ReadResponse(bufio.NewReader(io.LimitReader(s, 32768)), nil)
	if err != nil {
		return r
	}
	r.HTTP = resp.StatusCode
	// A forbidden or missing page is still a valid response from a protected
	// endpoint. Surface its HTTP status, and fail on server errors.
	if r.HTTP >= 200 && r.HTTP < 500 {
		r.Code = "ok"
	}
	return r
}
