package flowprobe

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
)

// Build a proposal in memory only. Reuse the same host, selector, profile,
// tag and transport validation as the worker. Never dial with proposed rights.
func (c *catalog) missingInbounds(ctx context.Context, f flow) ([]string, error) {
	draft := *c
	draft.allowed = map[string]bool{}
	for _, h := range c.hosts {
		iid := h.Inbound.ConfigProfileInboundUUID
		if !h.IsDisabled && uuid.MatchString(iid) {
			draft.allowed[iid] = true
		}
	}
	var missing []string
	for _, r := range draft.selectRoutes(ctx, f).routes {
		if r.problem != "" || r.inbound == "" {
			return nil, errors.New("cannot verify every published route")
		}
		if !c.allowed[r.inbound] && !slices.Contains(missing, r.inbound) {
			missing = append(missing, r.inbound)
		}
	}
	return missing, nil
}

// SyncAccess is an explicit upgrade action for already published flows.
// Scheduled probes and --dry-run never modify Remnawave.
func SyncAccess(ctx context.Context, db *sql.DB, vault *secretstore.Service, project string, apply bool,
	grant func(context.Context, *sql.DB, string, string, string, string, []string) error) error {
	if apply && grant == nil {
		return errors.New("missing health access writer")
	}
	flows, err := inventory(ctx, db, project)
	if err != nil || len(flows) == 0 {
		return errors.New("cannot verify active flows")
	}
	type group struct {
		cat                *catalog
		token, base, squad string
		ids                []string
	}
	byConn := map[string]*group{}
	for _, f := range flows {
		if f.username != "axottle-health-probe" || f.squadName != "axottle-health" {
			return errors.New("dedicated health account required")
		}
		g := byConn[f.connection]
		if g == nil {
			token, err := vault.RemnawaveToken(ctx, f.connection, f.stored)
			if err != nil {
				return errors.New("cannot read health connection")
			}
			c, why := openCatalog(ctx, f, token)
			if c == nil {
				return errors.New(why)
			}
			g = &group{cat: c, token: token, base: f.base, squad: f.squad}
			byConn[f.connection] = g
		}
		if f.squad != g.squad || f.base != g.base {
			return errors.New("inconsistent health connection")
		}
		ids, err := g.cat.missingInbounds(ctx, f)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if !slices.Contains(g.ids, id) {
				g.ids = append(g.ids, id)
			}
		}
	}
	for key, g := range byConn {
		fmt.Printf("flows=%d existing=%d missing=%d sync=%t\n", len(flows), len(g.cat.allowed), len(g.ids), apply)
		if !apply || len(g.ids) == 0 {
			continue
		}
		for _, f := range flows {
			if f.connection != key {
				continue
			}
			var valid bool
			err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1`+scope+` AND b.id=$2 AND b.active_version_id=$3 AND r.resource_id=$4 AND u.squad_uuid=$5 AND u.subscription_uuid=$6 AND c.id=$7)`, project, f.id, f.version, f.host, f.squad, f.short, key).Scan(&valid)
			if err != nil || !valid {
				return errors.New("published flow changed during inspection")
			}
		}
		if err := grant(ctx, db, g.base, g.token, key, g.squad, g.ids); err != nil {
			return errors.New("cannot verify service squad update")
		}
	}
	return nil
}
