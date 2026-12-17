package tcprelay

import (
	"context"
	"errors"
	"testing"
)

func TestRelayAddress(t *testing.T) {
	b := Binding{Config: Config{ListenIP: "1.1.1.1", TargetIP: "8.8.8.8", Port: 443, Limit: 256, ServerName: "bridge.example"}}
	if b.Address() != b.ListenIP || b.CheckAddress(t.Context(), func(context.Context, string) ([]string, error) { t.Fatal("lookup for IP"); return nil, nil }) != nil {
		t.Fatal("lost IPv4 fallback")
	}
	if ClientDomain("", "Site.Example.") != "site.example" {
		t.Fatal("missing site fallback")
	}
	b.ClientAddress = ClientDomain(" Relay.Example. ", "site.example")
	if b.Address() != "relay.example" || b.ServerName != "bridge.example" || b.ListenIP != "1.1.1.1" {
		t.Fatal(b)
	}
	for _, test := range []struct {
		ips []string
		err error
		ok  bool
	}{
		{[]string{"1.1.1.1"}, nil, true},
		{[]string{"1.1.1.1", "8.8.8.8"}, nil, false},
		{[]string{"1.1.1.1", "::1"}, nil, false},
		{[]string{"1.1.1.2"}, nil, false},
		{nil, nil, false},
		{nil, errors.New("timeout"), false},
	} {
		err := b.CheckAddress(t.Context(), func(ctx context.Context, name string) ([]string, error) {
			if _, ok := ctx.Deadline(); !ok || name != "relay.example." {
				t.Fatal("wrong DNS lookup", name)
			}
			return test.ips, test.err
		})
		if (err == nil) != test.ok {
			t.Fatal(test, err)
		}
	}
	for _, bad := range []string{"bridge.example", "1.1.1.1", "https://relay.example", "router.local", "relay.example:443", "relay.example/foo"} {
		b.ClientAddress = bad
		if b.Valid() {
			t.Fatal("invalid address", bad)
		}
	}
}
