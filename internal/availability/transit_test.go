package availability

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestCDNTransitDial(t *testing.T) {
	for _, tc := range []struct {
		ip, expected, code string
		success            bool
	}{{"1.2.3.4", "1.2.3.4:2053", "tcp", false}, {"2606:4700::1", "[2606:4700::1]:2053", "ok", true}} {
		tries := 0
		x := transitCheck(t.Context(), Target{IP: tc.ip}, func(ctx context.Context, network, addr string) (net.Conn, error) {
			tries++
			if network != "tcp" || addr != tc.expected {
				t.Fatal(network, addr)
			}
			if tc.success && tries == 2 {
				a, b := net.Pipe()
				b.Close()
				return a, nil
			}
			return nil, errors.New("timeout")
		})
		if tries != 2 || x.Code != tc.code {
			t.Fatal(x, tries)
		}
	}
}
func TestCDNTransitRejectsInternal(t *testing.T) {
	for _, target := range []string{"127.0.0.1", "fc00::1", "192.168.0.1", "169.254.169.254", "::ffff:8.8.8.8", "8.8.8.8:443"} {
		q := Request{Transit: true, Targets: []Target{{Host: "e.example.org", IP: target}}, Expires: time.Now().Unix() + 10}
		if _, err := q.Execute(t.Context()); err == nil {
			t.Fatal(target)
		}
	}
}
