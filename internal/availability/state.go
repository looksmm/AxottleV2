package availability

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2/internal/healthpolicy"
)

type Reading struct {
	Sample
	At       int64  `json:"at"`
	OK       int    `json:"ok"`
	Total    int    `json:"total"`
	Flows    int    `json:"flows,omitempty"`
	Revision string `json:"revision,omitempty"`
	Failed   int    `json:"failed,omitempty"`
	Passed   int    `json:"passed,omitempty"`
	Alarm    bool   `json:"alarm,omitempty"`
	Stale    bool   `json:"stale,omitempty"`
}

type Signal struct {
	Status  string `json:"status"`
	Title   string `json:"title"`
	Percent int    `json:"percent"`
	Delta   int    `json:"delta"`
	Since   int64  `json:"since"`
}

type State struct {
	Target
	Relay   *RelayCheck        `json:"relay,omitempty"`
	Project string             `json:"project"`
	Agent   string             `json:"agent"`
	Sources map[string]Reading `json:"sources"`
	Signal  Signal             `json:"signal"`
	Next    int                `json:"next"`
}

func (s *State) add(source string, r Reading, pol healthpolicy.Policy) bool {
	old := s.Sources[source]
	if r.At <= old.At {
		return false
	}
	if old.Revision != r.Revision {
		old = Reading{}
	}
	if r.At-old.At > ttl(source, pol) {
		old.Passed = 0
		old.Failed = 0
	}
	r.Alarm = old.Alarm
	if r.Total > 0 {
		if r.OK < r.Total {
			r.Failed = min(1000, old.Failed+1)
			if r.Failed >= pol.Failures {
				r.Alarm = true
			}
		} else {
			r.Passed = min(1000, old.Passed+1)
			if r.Passed >= pol.Recoveries {
				r.Alarm = false
			}
		}
	}
	s.Sources[source] = r
	return true
}

func ttl(source string, p healthpolicy.Policy) int64 {
	interval := p.PeerEvery
	switch source {
	case "core":
		interval = p.FrontEvery
	case "xray":
		interval = p.Tunnel
	}
	return int64(interval*2 + 90)
}

func Stage(c string) string {
	switch c {
	case "dns":
		return "ошибка DNS"
	case "dns_mismatch":
		return "DNS не указывает на ноду"
	case "tcp":
		return "TCP недоступен"
	case "certificate":
		return "ошибка сертификата"
	case "tls_timeout":
		return "тайм-аут TLS"
	case "tls":
		return "ошибка TLS"
	case "http":
		return "ошибка HTTP"
	case "ok":
		return "доступен"
	}
	return "нет данных"
}

// RefreshReadings recomputes freshness on an inventory copy. The UI never advances incident counters.
func (s *State) RefreshReadings(now time.Time, p healthpolicy.Policy, names map[string]string) {
	s.summarize(now.Unix(), p, names)
}
func (s *State) summarize(now int64, p healthpolicy.Policy, peers map[string]string) {
	var lines []string
	var bad, unknown, retired, pending, recovering bool
	rate := 100
	nPeers, okPeers := 0, 0
	// Confirmation is independent for each source. A passing peer cannot
	// close an incident on Core. Unknown measurements are never recovery.
	var alerts []string
	for key, r := range s.Sources {
		if key == "core" && !p.Front || key != "core" && key != "xray" && (!p.Peers || peers[key] == "") {
			delete(s.Sources, key)
			retired = retired || r.Alarm
			continue
		}
		r.Stale = now-r.At > ttl(key, p) || r.At > now+60
		s.Sources[key] = r
		if r.Stale || r.Total == 0 {
			unknown = true
			continue
		}
		pending = pending || r.Failed > 0 && !r.Alarm
		if r.Alarm {
			bad = true
			if r.Passed > 0 {
				recovering = true
			}
			if key == "xray" {
				rate = min(rate, (100*r.OK+r.Total/2)/r.Total)
			}
			if key == "core" && r.OK == 0 {
				rate = 0
			}
		}
		switch key {
		case "core":
			text := "HTTPS 443 с панели — " + Stage(r.Code)
			if s.Relay != nil {
				text = fmt.Sprintf("Relay на TCP/%d через %s — %s", s.Relay.Port, s.Relay.SNI, Stage(r.Code))
			}
			if r.TCP > 0 && r.TLS == 0 {
				text += " · TCP установлен"
			}
			if r.Evidence == "zero" {
				text += " · агент видел соединение без входящих данных"
			} else if r.Evidence == "received" {
				text += " · агент видел входящие данные"
			}
			lines = append([]string{text}, lines...)
		case "xray":
			lines = append(lines, fmt.Sprintf("Xray — %d из %d · затронуто Flow %d", r.OK, r.Total, r.Flows))
		default:
			nPeers++
			okPeers += r.OK
			if r.Alarm && r.OK == 0 {
				alerts = append(alerts, peers[key])
			}
		}
	}
	if nPeers > 0 {
		msg := fmt.Sprintf("HTTPS с нод — %d из %d", okPeers, nPeers)
		if len(alerts) > 0 {
			slices.Sort(alerts)
			msg += " · сбой с " + strings.Join(alerts[:min(4, len(alerts))], ", ")
			rate = min(rate, (100*okPeers+nPeers/2)/nPeers)
		}
		lines = append(lines, msg)
	}
	sig := Signal{Status: "ok", Title: strings.Join(lines, "\n"), Percent: rate, Delta: p.Delta}
	if bad {
		if recovering && s.Signal.Status == "incident" {
			sig.Percent = s.Signal.Percent
		}
		sig.Status = "incident"
		sig.Since = s.Signal.Since
		if sig.Since == 0 {
			sig.Since = now
		}
	} else if pending {
		sig.Status = "pending"
	} else if len(lines) == 0 || unknown || retired {
		sig.Status = "unknown"
	}
	s.Signal = sig
}

type Node struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Target
	Relay   *RelayCheck `json:"relay,omitempty"`
	Agent   string      `json:"-"`
	Capable bool        `json:"capable"`
	Live    bool        `json:"live"`
	Paused  bool        `json:"paused"`
	State   State       `json:"state"`
	Updated time.Time   `json:"updated"`
}
