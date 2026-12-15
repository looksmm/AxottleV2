package availability

import (
	"io"
	"net"
	"testing"
	"time"
)

func TestEstablishedCounters(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:0", "[::1]:0"} {
		l, e := net.Listen("tcp", addr)
		if e != nil {
			t.Fatal(e)
		}
		defer l.Close()
		c, e := net.Dial("tcp", l.Addr().String())
		if e != nil {
			t.Fatal(e)
		}
		defer c.Close()
		s, e := l.Accept()
		if e != nil {
			t.Fatal(e)
		}
		defer s.Close()
		peer := s.RemoteAddr().(*net.TCPAddr).AddrPort()
		local := s.LocalAddr().(*net.TCPAddr).AddrPort()
		cookie, n, ok := socket(peer, local)
		if !ok || n != 0 {
			t.Fatal(addr, ok, n)
		}
		s.SetDeadline(time.Now().Add(time.Second))
		c.Write([]byte("health"))
		if _, e = io.ReadFull(s, make([]byte, 6)); e != nil {
			t.Fatal(e)
		}
		other, n, ok := socket(peer, local)
		if !ok || n != 6 || cookie != other {
			t.Fatal(addr, ok, n)
		}
		if _, _, ok = socket(local, local); ok {
			t.Fatal("unrelated connection")
		}
	}
}
