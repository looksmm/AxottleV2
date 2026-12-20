package hostsecurity

import (
	"os"
	"strconv"
	"strings"
	"time"
)

type Metrics struct {
	CPU  *float64 `json:"cpu_percent"`
	RAM  *float64 `json:"ram_percent"`
	Disk *float64 `json:"disk_percent"`
	RX   *float64 `json:"rx_bytes_sec"`
	TX   *float64 `json:"tx_bytes_sec"`
}

type Sampler struct {
	at                  time.Time
	ticks, idle, rx, tx uint64
	hasCPU, hasNet      bool
}

func read(path string) string { b, _ := os.ReadFile(path); return string(b) }

func (s *Sampler) Sample(now time.Time, dir string) Metrics {
	v := s.measure(now, read("/proc/stat"), read("/proc/meminfo"), read("/proc/net/dev"))
	v.Disk = diskUsage(dir)
	return v
}

func ratio(used, total uint64) *float64 {
	if total == 0 || used > total {
		return nil
	}
	v := 100 * float64(used) / float64(total)
	return &v
}

func cpu(line string) (uint64, uint64, bool) {
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, false
	}
	var total, idle uint64
	for i, v := range fields[1:min(9, len(fields))] {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return 0, 0, false
		}
		total += n
		if i == 3 || i == 4 {
			idle += n
		}
	}
	return total, idle, true
}

func (s *Sampler) measure(now time.Time, stat, mem, net string) Metrics {
	var v Metrics
	line, _, _ := strings.Cut(stat, "\n")
	ticks, idle, cpuOK := cpu(line)
	if cpuOK && s.hasCPU && ticks > s.ticks && idle >= s.idle {
		v.CPU = ratio((ticks-s.ticks)-(idle-s.idle), ticks-s.ticks)
	}
	var total, avail uint64
	haveAvail := false
	for _, row := range strings.Split(mem, "\n") {
		f := strings.Fields(row)
		if len(f) < 2 {
			continue
		}
		n, e := strconv.ParseUint(f[1], 10, 64)
		if e != nil {
			continue
		}
		switch f[0] {
		case "MemTotal:":
			total = n
		case "MemAvailable:":
			avail = n
			haveAvail = true
		}
	}
	if haveAvail {
		v.RAM = ratio(total-avail, total)
	}
	var rx, tx uint64
	netOK := false
	for _, row := range strings.Split(net, "\n") {
		name, rest, ok := strings.Cut(row, ":")
		f := strings.Fields(rest)
		if !ok || strings.TrimSpace(name) == "lo" || len(f) < 9 {
			continue
		}
		a, e := strconv.ParseUint(f[0], 10, 64)
		b, err := strconv.ParseUint(f[8], 10, 64)
		if e != nil || err != nil {
			continue
		}
		netOK = true
		rx += a
		tx += b
	}
	if elapsed := now.Sub(s.at).Seconds(); elapsed > 0 && netOK && s.hasNet && rx >= s.rx && tx >= s.tx {
		a, b := float64(rx-s.rx)/elapsed, float64(tx-s.tx)/elapsed
		v.RX, v.TX = &a, &b
	}
	*s = Sampler{now, ticks, idle, rx, tx, cpuOK, netOK}
	return v
}
