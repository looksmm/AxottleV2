package xraytest

import (
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// Link simulates the loss of a local path without changing a network
// interface or firewall. It can forward only to a fixed IPv4 loopback port.
type Link struct {
	listener *net.TCPListener
	mu       sync.Mutex
	down     bool
	epoch    int
	opens    int
	links    map[net.Conn]net.Conn
	wg       sync.WaitGroup
}

func NewLink(t testing.TB, dst int) *Link {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	b := &Link{listener: l, links: make(map[net.Conn]net.Conn)}
	addr := (&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: dst}).String()
	b.wg.Go(func() {
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			b.mu.Lock()
			epoch, down := b.epoch, b.down
			b.mu.Unlock()
			if down {
				in.Close()
				continue
			}
			b.wg.Go(func() { b.forward(in, addr, epoch) })
		}
	})
	t.Cleanup(func() { l.Close(); b.Cut(); b.wg.Wait() })
	return b
}

func (b *Link) forward(in net.Conn, addr string, epoch int) {
	defer in.Close()
	out, err := net.DialTimeout("tcp4", addr, time.Second)
	if err != nil {
		return
	}
	defer out.Close()
	b.mu.Lock()
	if b.down || b.epoch != epoch {
		b.mu.Unlock()
		return
	}
	b.opens++
	b.links[in] = out
	b.mu.Unlock()
	defer func() { b.mu.Lock(); delete(b.links, in); b.mu.Unlock() }()
	b.wg.Go(func() { _, _ = io.Copy(out, in); out.Close() })
	_, _ = io.Copy(in, out)
}

func (b *Link) Port() int  { return b.listener.Addr().(*net.TCPAddr).Port }
func (b *Link) Opens() int { b.mu.Lock(); defer b.mu.Unlock(); return b.opens }
func (b *Link) Cut() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.epoch++
	b.down = true
	for a, v := range b.links {
		a.Close()
		v.Close()
	}
}
func (b *Link) Restore() { b.mu.Lock(); b.down = false; b.mu.Unlock() }
