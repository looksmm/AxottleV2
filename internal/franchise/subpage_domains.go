package franchise

import (
	"context"
	"database/sql"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2-engine/runtime/subpool"
)

// DeliveryDomain describes a published route, not a pending change to the bot.
// Only expose the public identifiers to the panel.
type DeliveryDomain struct {
	ID                                             string `json:"id"`
	Domain                                         string `json:"domain"`
	Squad                                          string `json:"-"`
	Page                                           string `json:"-"`
	Partner                                        bool   `json:"-"`
	Published                                      string `json:"-"`
	GatewayIP                                      string `json:"-"`
	gatewayProject, gatewayConnection, gatewayNode string
	registration                                   gatewayRegistration
	assigned                                       bool
}

// DeliveryDomains uses the same ownership checks as the public site. A host
// or squad left over from an older publication is not a current binding.
func (s Service) DeliveryDomains(ctx context.Context, project, connection, service string) ([]DeliveryDomain, error) {
	return deliveryDomains(ctx, s.DB, project, connection, service, false, s.Vault)
}

// LockDeliveryDomain serializes a probe assignment with the publication.
// Provision and publication take a conflicting lock on the service.
func LockDeliveryDomain(ctx context.Context, tx *sql.Tx, project, connection string, want DeliveryDomain, vault ...*secretstore.Service) bool {
	if want.ID == "" {
		return false
	}
	rows, err := deliveryDomains(ctx, tx, project, connection, want.ID, true, vault...)
	if err != nil || len(rows) != 1 || rows[0] != want {
		return false
	}
	// PostgreSQL cannot lock the nullable side of a LEFT JOIN.
	var page string
	err = tx.QueryRowContext(ctx, `SELECT page FROM franchise_setup WHERE service=$1 AND connection=$2 AND squad=$3 FOR SHARE NOWAIT`, want.ID, connection, want.Squad).Scan(&page)
	return err == nil && page == want.Page || err == sql.ErrNoRows && want.Page == ""
}

type domainQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func deliveryDomains(ctx context.Context, db domainQuery, project, connection, service string, lock bool, vault ...*secretstore.Service) ([]DeliveryDomain, error) {
	query := `SELECT s.id, s.live->>'Domain', s.live->>'External', COALESCE(f.page,''), s.live @> '{"PartnerDomain":true}', s.published::text
 FROM franchise_services s
 JOIN franchise_claims h ON h.service=s.id AND h.resource='host:'||(s.live->>'Domain')
 JOIN franchise_claims x ON x.service=s.id AND x.resource='external:'||(s.live->>'External')
 LEFT JOIN franchise_setup f ON f.service=s.id AND f.connection=$2 AND f.squad=s.live->>'External'
 WHERE s.project_id=$1 AND s.live->>'Connection'=$2 AND s.deletion IS NULL AND s.published IS NOT NULL
 AND ($3='' OR s.id=$3)
 ORDER BY s.live->>'Domain',s.id`
	if lock {
		query += " FOR SHARE OF s,h,x NOWAIT"
	}
	rows, err := db.QueryContext(ctx, query, project, connection, service)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []DeliveryDomain{}
	var hosts []string
	for rows.Next() {
		var d DeliveryDomain
		if err := rows.Scan(&d.ID, &d.Domain, &d.Squad, &d.Page, &d.Partner, &d.Published); err != nil {
			return nil, err
		}
		if !domainRE.MatchString(d.Domain) || len(d.Domain) > 253 || !uuidRE.MatchString(d.Squad) || !idRE.MatchString(d.ID) {
			return nil, ErrUnavailable
		}
		items = append(items, d)
		hosts = append(hosts, d.Domain)
	}
	if err = rows.Err(); err != nil || len(hosts) == 0 {
		return items, err
	}
	routes, err := managedRoutes(ctx, db, vault...)
	if err != nil {
		return nil, err
	}
	entries, err := subpool.ReadMany(ctx, db, hosts)
	if err != nil {
		return nil, err
	}
	for i := range items {
		d := &items[i]
		entry := entries[d.Domain]
		d.assigned = entry.Domain != ""
		if !d.UsesGateway() {
			continue
		}
		cfg, ok := routes.resolve(partnerHost{project, connection, d.ID, d.Domain}, entry)
		if !ok {
			continue
		}
		d.GatewayIP = cfg.IP
		if cfg.IP != routes.primary.IP {
			d.gatewayProject, d.gatewayConnection, d.gatewayNode = project, connection, entry.Node
			d.registration = routes.managed[entry.Node]
		}
	}
	return items, nil
}

// A transferred zone still has its original publication. Losing a gateway
// registration must never downgrade its signed check to a plain marker.
func (d DeliveryDomain) UsesGateway() bool { return d.Partner || d.assigned || d.GatewayIP != "" }

// CheckGateway performs only the public routing challenge. It must not issue
// domain grants, bind a domain, or change DNS (unlike publishing a franchise).
func (d DeliveryDomain) CheckGateway(ctx context.Context) bool {
	return (Service{}).CheckGateway(ctx, d)
}

// CheckGateway resolves secrets on demand and rechecks the registration.
// The delivery DTO never contains credentials or a reusable proof.
func (s Service) CheckGateway(ctx context.Context, d DeliveryDomain) bool {
	var proof string
	if d.UsesGateway() {
		routes, err := managedRoutes(ctx, s.DB, s.Vault)
		if err != nil || routes.managed[d.gatewayNode] != d.registration {
			return false
		}
		cfg := routes.primary
		if d.gatewayNode != "" {
			cfg, _ = routes.additional(d.gatewayProject, d.gatewayConnection, d.gatewayNode, d.GatewayIP)
		}
		if d.GatewayIP == "" || d.GatewayIP != cfg.IP {
			return false
		}
		proof = cfg.proof(d.ID, d.Domain, d.Squad)
	}
	return domainRE.MatchString(d.Domain) && uuidRE.MatchString(d.Squad) &&
		verifyGateway(ctx, Config{Domain: d.Domain, External: d.Squad}, proof) == nil
}
