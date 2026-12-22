package nativeengine

import (
	"context"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2/internal/subpage"
)

const poolCheckTTL = 15 * time.Minute

// There is one primary inventory per Core. Observations never change an
// assignment, a pool revision or eligibility for a domain operation.
type poolObservations struct {
	mu         sync.Mutex
	address    addressObservation
	controller controllerObservation
}

type addressObservation struct {
	scope, state string
	at           time.Time
}

type controllerObservation struct {
	generation           uint64
	scope, binding, node string
	started              time.Time
}

// A direct controller check bypasses public DNS. Use the same resolver and
// certificate criteria as a manual check, only for the configured main host.
// The delivery worker runs serially and may also wake for partner changes.
func (o *poolObservations) checkMain(ctx context.Context, cfg *subpage.Server, resolver poolResolver, certificate func(context.Context, string, string) bool) {
	if cfg.CheckOnly || cfg.SetupNode != "" || !subpage.ValidServerIP(cfg.Target) || !subpage.ValidServerDomain(cfg.Domain) {
		return
	}
	scope := deliveryInventory(cfg)
	o.mu.Lock()
	last := o.address
	o.mu.Unlock()
	if age := time.Since(last.at); last.scope == scope && age >= 0 && age < deliveryPeriod-time.Second {
		return
	}
	child, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	e := checkPoolDomain(child, poolDomain{Domain: cfg.Domain, IP: cfg.Target, Kind: "main"}, resolver, certificate)
	if child.Err() != nil {
		return
	}
	result := addressObservation{scope: scope, at: e.CheckedAt, state: "dns"}
	if !e.VerifiedAt.IsZero() {
		result.state = "https"
		if e.HTTPS {
			result.state = "ready"
		}
	}
	o.mu.Lock()
	o.address = result
	o.mu.Unlock()
}

// Invalidate at the start, including writes and failed reads. A late reply
// cannot repopulate the pool after a newer check or server change.
func (o *poolObservations) beginController() uint64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.controller = controllerObservation{started: time.Now().UTC(), generation: o.controller.generation + 1}
	return o.controller.generation
}

func (o *poolObservations) confirmController(generation uint64, cfg *subpage.Server, r subpage.Report, link adoptionStatus) {
	if generation == 0 || !canAdoptServer(cfg) || link.State != "linked" || !link.Online || link.Node == "" ||
		r.Agent != nil || r.Installation != "" || r.Problem != "" || r.Pages < 1 || r.Days < 1 || !activeDelivery(r, cfg) {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if generation == o.controller.generation {
		o.controller.scope = deliveryInventory(cfg)
		o.controller.binding = cfg.BindingRevision
		o.controller.node = link.Node
	}
}

func (o *poolObservations) apply(ctx context.Context, q bindingReader, p *poolView, cfg *subpage.Server, now time.Time) {
	o.mu.Lock()
	address, controller := o.address, o.controller
	o.mu.Unlock()
	var scope string
	if cfg != nil && cfg.Project == p.Project && cfg.Connection == p.Connection && !cfg.CheckOnly {
		scope = deliveryInventory(cfg)
	}
	for i := range p.Domains {
		d := &p.Domains[i]
		if d.State == "offline" || d.State == "gateway" {
			continue
		}
		if scope != "" && address.scope == scope && d.Kind == "main" && d.Domain == cfg.Domain && d.IP == cfg.Target &&
			!address.at.After(now) && now.Sub(address.at) < poolCheckTTL && (d.Checked == nil || address.at.After(*d.Checked)) {
			d.Checked, d.State = &address.at, address.state
		}
		if d.Checked != nil && (d.Checked.After(now) || now.Sub(*d.Checked) >= poolCheckTTL) {
			d.State = "unknown"
			d.Primary, d.Partner = false, false
		}
	}
	if scope == "" || controller.scope != scope || !canAdoptServer(cfg) || controller.started.After(now) || now.Sub(controller.started) >= 3*time.Minute {
		return
	}
	n := p.node(controller.node)
	s := n.Services
	if !n.Configured || !n.Ready || !n.Online || n.enrolled == nil || n.enrolled.After(controller.started) ||
		n.IP != cfg.Target || n.Domain != cfg.Domain || s == nil || s.CheckedAt != nil {
		return
	}
	b, err := readBinding(ctx, q, cfg)
	if err == nil && b.Node == "" && b.Version == controller.binding {
		s.CheckedAt, s.Subpage, s.Caddy = &controller.started, "running", "running"
	}
}
