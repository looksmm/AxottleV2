package flowprobe

import (
	"crypto/tls"
	"net/http/httptrace"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2/internal/healthpolicy"
)

type requestTrace struct {
	mu                       sync.Mutex
	start, handshake, secure time.Time
}

func (t *requestTrace) client() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		TLSHandshakeStart: func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.handshake = time.Now()
		},
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			if err != nil {
				return
			}
			t.mu.Lock()
			defer t.mu.Unlock()
			t.secure = time.Now()
		},
	}
}

func (t *requestTrace) snapshot(ipv6 bool, end time.Time, received bool) *healthpolicy.TunnelTiming {
	t.mu.Lock()
	defer t.mu.Unlock()
	v := &healthpolicy.TunnelTiming{Family: "ipv4", Phase: "connect", Connect: end.Sub(t.start).Milliseconds()}
	if ipv6 {
		v.Family = "ipv6"
	}
	if !t.handshake.IsZero() && !t.handshake.After(end) {
		v.Connect = t.handshake.Sub(t.start).Milliseconds()
		v.Phase = "tls"
		tlsEnd := end
		if !t.secure.IsZero() && !t.secure.After(end) {
			tlsEnd = t.secure
			v.Phase = "response"
			ms := end.Sub(t.secure).Milliseconds()
			v.Response = &ms
		}
		ms := tlsEnd.Sub(t.handshake).Milliseconds()
		v.TLS = &ms
	}
	if received {
		v.Phase = "complete"
	}
	return v
}
