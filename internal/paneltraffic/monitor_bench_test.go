package paneltraffic

import (
	"runtime"
	"testing"
	"time"
)

var benchReport Report

func BenchmarkTrafficAccounting(b *testing.B) {
	m, _ := fixedClock()
	m.settings.Paused = true
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var id sourceID
		id[0] = byte(i)
		s, why := m.begin(id, service)
		m.finish(s, service, why, 204, 120, 670)
	}
	runtime.KeepAlive(m)
}

func BenchmarkSourceRanking(b *testing.B) {
	for _, test := range []struct {
		name  string
		slots int
	}{{"one", 1}, {"full", minutes}} {
		b.Run(test.name, func(b *testing.B) {
			m, now := fixedClock()
			for minute := 0; minute < test.slots; minute++ {
				*now = now.Add(time.Minute)
				for i := 0; i < maxSources; i++ {
					var id sourceID
					id[0], id[1] = byte(i), byte(i>>8)
					s, why := m.begin(id, service)
					m.finish(s, service, why, 204, 120, 670)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				benchReport = m.Snapshot()
			}
			if benchReport.Groups[service].Requests != int64(test.slots*maxSources) || len(benchReport.Sources) != 5 || benchReport.Sources[0].Requests != int64(test.slots) {
				b.Fatal("inconsistent ranking")
			}
		})
	}
}
