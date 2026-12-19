package flowconfig

import (
	"net"
	"testing"
)

func TestCDNTarget(t *testing.T) {
	ips := []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("10.0.0.1"), net.ParseIP("169.254.169.254"), net.ParseIP("1.2.3.4")}
	if yandexTarget("a.yccdn.ru.evil.org", ips) != "" || yandexTarget("notyccdn.ru", ips) != "" || yandexTarget("abc.topology.gslb.yccdn.ru.", ips) != "1.2.3.4" {
		t.Fatal("invalid DNS guard")
	}
}
