package hostsecurity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJournalOnlyPublishesCounters(t *testing.T) {
	data := `{"MESSAGE":"Failed password for private from 192.0.2.1 port 50000 ssh2"}
{"MESSAGE":"Failed publickey for private from 192.0.2.1 port 60000 ssh2"}
{"MESSAGE":"Failed password for invalid user x from 2001:db8::1 port 60000 ssh2"}
{"MESSAGE":"Accepted publickey for owner from 198.51.100.4 port 1234 ssh2"}
{"MESSAGE":"session closed"}`
	v, err := parseJournal(strings.NewReader(data))
	if err != nil || v.Failed != 3 || v.Accepted != 1 || v.Sources != 2 || v.Peak != 2 || v.Partial {
		t.Fatal(v, err)
	}
	v.At = 2000
	p := filepath.Join(t.TempDir(), "summary.json")
	if err := publish(p, v); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if strings.ContainsAny(string(b), "@") || strings.Contains(string(b), "192.") || strings.Contains(string(b), "private") || strings.Contains(string(b), "owner") || !json.Valid(b) {
		t.Fatal("retained journal data")
	}
	if ReadSSH(p, 2100) == nil || ReadSSH(p, 2200) != nil || ReadSSH(p, 1999) != nil {
		t.Fatal("freshness")
	}
	v.Sources = 10
	if publish(p, v) != nil || ReadSSH(p, 2000) != nil {
		t.Fatal("invalid counters")
	}
}
func TestJournalBounds(t *testing.T) {
	for _, data := range []string{"bad input", strings.Repeat("{\"MESSAGE\":\"Accepted key\"}\n", maxEntries+1)} {
		v, e := parseJournal(strings.NewReader(data))
		if e != nil || !v.Partial || v.Accepted > maxEntries {
			t.Fatal(v, e)
		}
	}
	if _, e := parseJournal(strings.NewReader(strings.Repeat("x", 70000))); e == nil {
		t.Fatal("oversized entry")
	}
}
func TestHostMetrics(t *testing.T) {
	var s Sampler
	at := time.Unix(2000, 0)
	m := s.measure(at, "cpu 2 0 2 6 0", "MemTotal: 100 kB\nMemAvailable: 45 kB", "lo: 222 0 0 0 0 0 0 0 22\neth0: 10 0 0 0 0 0 0 0 20")
	if m.CPU != nil || m.RX != nil || m.RAM == nil || *m.RAM != 55 {
		t.Fatal(m)
	}
	m = s.measure(at.Add(time.Second*10), "cpu 4 0 2 14 0", "", "eth0: 110 0 0 0 0 0 0 0 50")
	if m.CPU == nil || *m.CPU != 20 || m.RX == nil || *m.RX != 10 || *m.TX != 3 || m.RAM != nil {
		t.Fatal(m)
	}
	m = s.measure(at.Add(time.Minute), "cpu 1 0 1 0", "", "eth0: 0 0 0 0 0 0 0 0 0")
	if m.CPU != nil || m.RX != nil {
		t.Fatal("counter reset")
	}
}
