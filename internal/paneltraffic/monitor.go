// Package paneltraffic bounds interactive HTTP work and keeps short-lived,
// process-local counters. It does not record URLs, headers, credentials or bodies.
package paneltraffic

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"math/bits"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

type group int

const (
	login group = iota
	api
	web
	health
	monitor
	service
	groups
	maxSources = 8192
	minutes    = 15
)

type policy struct {
	name                                                     string
	perSecond, burst, totalPerSecond, totalBurst, concurrent int
}

// Independent budgets keep status checks and owner diagnostics available when
// a more expensive class is saturated. Agent long polls and shared gateways
// are counted separately and do not consume interactive user quotas.
var policies = [groups]policy{
	login:   {"login", 1, 10, 12, 24, 8},
	api:     {"api", 60, 180, 600, 1200, 192},
	web:     {"web", 100, 300, 1200, 2400, 256},
	health:  {"health", 20, 90, 150, 300, 96},
	monitor: {"monitor", 2, 6, 20, 40, 8},
	service: {name: "services"},
}

const Path = "/api/v1/panel/traffic"

func classify(path string) group {
	switch path {
	case Path, SecurityPath:
		return monitor
	case "/health", "/api/v1/core/status":
		return health
	case "/api/v1/auth/login", "/api/v1/setup/admin":
		return login
	}
	switch {
	case strings.HasPrefix(path, "/api/"):
		return api
	case strings.HasPrefix(path, "/agent/v1/"), strings.HasPrefix(path, "/franchise-store/"), strings.HasPrefix(path, "/routing/"), strings.HasPrefix(path, "/status/"):
		return service
	default:
		return web
	}
}

type bucket struct {
	last   time.Time
	tokens float64
}

func (b *bucket) ready(now time.Time, rate, capacity int) bool {
	if b.last.IsZero() {
		b.tokens = float64(capacity)
		b.last = now
	}
	if elapsed := now.Sub(b.last); elapsed > 0 {
		b.tokens = min(float64(capacity), b.tokens+elapsed.Seconds()*float64(rate))
		b.last = now
	}
	return b.tokens >= 1
}

type Counters struct {
	Requests int64 `json:"requests"`
	Received int64 `json:"received_bytes"`
	Sent     int64 `json:"sent_bytes"`
	Denied   int64 `json:"denied"`
	Limited  int64 `json:"limited"`
	NotFound int64 `json:"not_found"`
	TooLarge int64 `json:"too_large"`
	Errors   int64 `json:"errors"`
}

func (c *Counters) add(v Counters) {
	c.Requests += v.Requests
	c.Received += v.Received
	c.Sent += v.Sent
	c.Denied += v.Denied
	c.Limited += v.Limited
	c.NotFound += v.NotFound
	c.TooLarge += v.TooLarge
	c.Errors += v.Errors
}

type period struct {
	At int64 `json:"at"`
	Counters
}

func (p *period) record(at int64, v Counters) {
	if p.At != at {
		*p = period{At: at}
	}
	p.add(v)
}

type sourceID [16]byte

type source struct {
	last      int64
	populated uint16 // one bit per minute slot
	overflow  bool
	inFlight  int32
	budgets   [groups]bucket
	history   [minutes]period
}

type Monitor struct {
	mu       sync.Mutex
	settings Settings
	pending  [2]period
	key      [32]byte
	start    time.Time
	now      func() time.Time
	sources  map[sourceID]*source
	// Shared fallback buckets bound memory and work on a burst of new addresses.
	overflow      [128]source
	overflowUntil int64
	nextGC        int64
	totals        [groups]bucket
	nextAlert     [groups]int64
	active        [groups]int
	seconds       [60][groups]groupSecond
	history       [minutes][groups]period
}

func New() *Monitor {
	m := &Monitor{sources: make(map[sourceID]*source), now: time.Now, start: time.Now(), settings: Defaults()}
	rand.Read(m.key[:])
	return m
}

// peer is the address already resolved by Core's trusted proxy policy.
// Group IPv6 addresses by /64. The random key changes on restart.
func (m *Monitor) sourceKey(peer string) sourceID {
	var ip netip.Addr
	if v, err := netip.ParseAddrPort(peer); err == nil {
		ip = v.Addr()
	} else {
		ip, _ = netip.ParseAddr(peer)
	}
	ip = ip.Unmap().WithZone("")
	if ip.Is6() {
		ip = netip.PrefixFrom(ip, 64).Masked().Addr()
	}
	h := hmac.New(sha256.New, m.key[:])
	h.Write(ip.AsSlice())
	return sourceID(h.Sum(nil)[:16])
}

func (m *Monitor) lookup(id sourceID, now int64) *source {
	if now >= m.nextGC {
		m.nextGC = now + 60
		for k, s := range m.sources {
			if s.inFlight == 0 && s.last <= now-minutes*60 {
				delete(m.sources, k)
			}
		}
	}
	s := m.sources[id]
	if s == nil {
		if len(m.sources) >= maxSources {
			s = &m.overflow[int(id[0])%len(m.overflow)]
			s.overflow = true
		} else {
			s = &source{}
			m.sources[id] = s
		}
	}
	s.last = now
	return s
}

type admission uint8

const (
	admitted admission = iota
	sourceLimit
	rateLimit
	concurrentLimit
)

func (m *Monitor) begin(id sourceID, g group) (*source, admission) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	s := m.lookup(id, now.Unix())
	s.inFlight++
	p := m.settings.limit(g)
	if g != service {
		local, global := &s.budgets[g], &m.totals[g]
		enforceLocal := !m.settings.Paused || (g != api && g != web && g != login)
		switch {
		case m.active[g] >= p.concurrent:
			return s, concurrentLimit
		case enforceLocal && !local.ready(now, p.perSecond, p.burst):
			return s, sourceLimit
		case !global.ready(now, p.totalPerSecond, p.totalBurst):
			return s, rateLimit
		}
		if enforceLocal {
			local.tokens--
		}
		global.tokens--
	}
	m.active[g]++
	return s, admitted
}

// WindowStats counts each completed HTTP 429 exactly once. An admitted
// request can still be limited by its handler.
type WindowStats struct {
	Counters
	BySource      int64 `json:"by_source"`
	ByRate        int64 `json:"by_rate"`
	ByConcurrency int64 `json:"by_concurrency"`
	ByHandler     int64 `json:"by_handler"`
}

type groupSecond struct {
	at int64
	WindowStats
}

func (m *Monitor) record(s *source, g group, sec int64, v Counters, decision admission) {
	minute := sec - sec%60
	i := (sec / 60) % minutes
	slot := &m.seconds[sec%60][g]
	if slot.at != sec {
		*slot = groupSecond{at: sec}
	}
	slot.Counters.add(v)
	if v.Limited != 0 {
		switch decision {
		case sourceLimit:
			slot.BySource++
		case rateLimit:
			slot.ByRate++
		case concurrentLimit:
			slot.ByConcurrency++
		case admitted:
			slot.ByHandler++
		}
	}
	m.pending[sec/3600%2].record(sec-sec%3600, v)
	m.history[i][g].record(minute, v)
	if s.overflow {
		// Use the same calendar minutes as the completed source ranking.
		m.overflowUntil = minute + minutes*60
	}
	s.last = sec
	s.populated |= 1 << i
	s.history[i].record(minute, v)
}

// Called under m.mu for both the dashboard and the alert sampler.
func (m *Monitor) lastMinute(now int64) (all Counters, byGroup [groups]WindowStats, peak int64) {
	for i := range m.seconds {
		var requests int64
		for g := range byGroup {
			v := &m.seconds[i][g]
			if v.at <= now-60 || v.at > now {
				continue
			}
			requests += v.Requests
			dst := &byGroup[g]
			dst.Counters.add(v.Counters)
			dst.BySource += v.BySource
			dst.ByRate += v.ByRate
			dst.ByConcurrency += v.ByConcurrency
			dst.ByHandler += v.ByHandler
		}
		peak = max(peak, requests)
	}
	for i := range byGroup {
		all.add(byGroup[i].Counters)
	}
	return
}

// Return true for the first local rejection per group in a 60-second interval.
// The caller emits the warning after releasing the accounting lock.
func (m *Monitor) finish(s *source, g group, decision admission, status int, received, sent int64) bool {
	c := Counters{Requests: 1, Received: received, Sent: sent}
	switch {
	case status == 401 || status == 403:
		c.Denied = 1
	case status == 404:
		c.NotFound = 1
	case status == 413:
		c.TooLarge = 1
	case status == 429:
		c.Limited = 1
	case status >= 500:
		c.Errors = 1
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s.inFlight--
	if decision == admitted {
		m.active[g]--
	}
	now := m.now().Unix()
	m.record(s, g, now, c, decision)
	if decision != admitted && c.Limited != 0 && now >= m.nextAlert[g] {
		m.nextAlert[g] = now + 60
		return true
	}
	return false
}

type GroupStats struct {
	LastMinute WindowStats `json:"last_minute"`
	Name       string      `json:"name"`
	Active     int         `json:"active"`
	PerSecond  int         `json:"per_second"`
	Burst      int         `json:"burst"`
	MaxActive  int         `json:"max_active"`
	Counters
}
type SourceStats struct {
	ID string `json:"id"`
	Counters
}
type Report struct {
	Paused     bool               `json:"protection_paused"`
	At         int64              `json:"at"`
	Since      int64              `json:"since"`
	LastMinute Counters           `json:"last_minute"`
	Peak       int64              `json:"peak_rps"`
	Active     int                `json:"active"`
	Trend      [minutes]period    `json:"trend"`
	Groups     [groups]GroupStats `json:"groups"`
	Sources    []SourceStats      `json:"sources"`
	Partial    bool               `json:"partial"`
	Signals    []string           `json:"signals"`
}

func (m *Monitor) Snapshot() Report {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now().Unix()
	first := now - now%60 - (minutes-1)*60
	r := Report{At: now, Since: m.start.Unix(), Partial: now < m.overflowUntil, Sources: make([]SourceStats, 0, 5), Signals: []string{}}
	r.Paused = m.settings.Paused
	var byGroup [groups]WindowStats
	r.LastMinute, byGroup, r.Peak = m.lastMinute(now)
	for g := range policies {
		p := m.settings.limit(group(g))
		r.Active += m.active[g]
		r.Groups[g] = GroupStats{LastMinute: byGroup[g], Name: p.name, Active: m.active[g], PerSecond: p.perSecond, Burst: p.burst, MaxActive: p.concurrent}
	}
	for i := range r.Trend {
		at := first + int64(i)*60
		r.Trend[i].At = at
		for g, v := range m.history[at/60%minutes] {
			if v.At == at {
				r.Trend[i].add(v.Counters)
				r.Groups[g].add(v.Counters)
			}
		}
	}
	// Rank raw IDs before encoding so ties don't allocate a string for each peer.
	type candidate struct {
		id       sourceID
		src      *source
		requests int64
	}
	top := make([]candidate, 0, 6)
	for id, s := range m.sources {
		if s.last < first {
			continue
		}
		v := candidate{id: id, src: s}
		// Usually only a few of the 15 minute slots have ever been used.
		// Sum the remaining fields only for the five displayed sources.
		for mask := s.populated; mask != 0; mask &= mask - 1 {
			p := &s.history[bits.TrailingZeros16(mask)]
			if p.At >= first && p.At <= now {
				v.requests += p.Requests
			}
		}
		if v.requests == 0 || len(top) == 5 && v.requests < top[4].requests {
			continue
		}
		j, _ := slices.BinarySearchFunc(top, v, func(a, b candidate) int {
			if a.requests != b.requests {
				if a.requests > b.requests {
					return -1
				}
				return 1
			}
			return bytes.Compare(a.id[:], b.id[:])
		})
		if j < 5 {
			top = slices.Insert(top, j, v)
			top = top[:min(5, len(top))]
		}
	}
	for _, v := range top {
		stats := SourceStats{ID: hex.EncodeToString(v.id[:6])}
		for i := range v.src.history {
			p := &v.src.history[i]
			if p.At >= first && p.At <= now {
				stats.add(p.Counters)
			}
		}
		r.Sources = append(r.Sources, stats)
	}
	c := r.LastMinute
	if c.Limited >= m.settings.Limited {
		r.Signals = append(r.Signals, "limited")
	}
	if c.Denied >= m.settings.Denied && c.Denied*5 >= c.Requests {
		r.Signals = append(r.Signals, "denied")
	}
	if c.NotFound >= 30 && c.NotFound*3 >= c.Requests {
		r.Signals = append(r.Signals, "not_found")
	}
	if c.Errors >= 5 && c.Errors*10 >= c.Requests {
		r.Signals = append(r.Signals, "errors")
	}
	if r.Partial {
		r.Signals = append(r.Signals, "partial")
	}
	return r
}
