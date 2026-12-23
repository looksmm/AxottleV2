package franchise

import (
	"context"
	"crypto/hmac"
	"database/sql"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2-engine/runtime/subpool"
)

type gatewayRegistration struct {
	agent, enrollment string
}

// An agent can temporarily lose connectivity without invalidating the
// independently running gateway. A change of enrollment, role or owner
// invalidates its registration immediately.
const gatewayInventory = ` FROM nodes n
 JOIN agents a ON a.node_id=n.id AND a.role='node'
 JOIN remnawave_connections c ON c.id=n.connection_id AND c.project_id=n.project_id
 WHERE n.status='active' AND n.node_type='subscription' AND n.runtime_mode='subscription_page'
 AND n.management_mode='axottle_managed' AND a.status IN ('enrolled','online','offline')`

func managedRoutes(ctx context.Context, db domainQuery, vaults ...*secretstore.Service) (partnerRoutes, error) {
	r := coreRoutes()
	if len(vaults) == 0 || vaults[0] == nil {
		return r, nil
	}
	vault := vaults[0]
	switch q := db.(type) {
	case *sql.Tx:
		if q == nil {
			return partnerRoutes{}, ErrUnavailable
		}
		vault = vault.WithTx(q)
	case *sql.DB:
		if q == nil {
			return partnerRoutes{}, ErrUnavailable
		}
	}
	managed, err := subpool.ManagedGateways(ctx, vault)
	if err != nil {
		return partnerRoutes{}, ErrUnavailable
	}
	if len(managed) == 0 {
		return r, nil
	}
	if db == nil || r.invalid {
		return partnerRoutes{}, ErrUnavailable
	}
	if r.byNode == nil {
		r.byNode = make(map[string]partnerGateway)
	}
	// A retired registration no longer reserves a file address. Neither a
	// live nor a pending registration may share a route or credential.
	keys := map[string]bool{r.primary.Key: true}
	ips := map[string]bool{r.primary.IP: true}
	for _, file := range r.byNode {
		keys[file.Key], ips[file.IP] = true, true
	}
	ids := make([]string, 0, len(managed))
	byNode := make(map[string]subpool.ManagedGateway, len(managed))
	for _, g := range managed {
		if keys[g.Key] {
			return partnerRoutes{}, ErrConflict
		}
		ids = append(ids, g.Node)
		byNode[g.Node] = g
	}
	rows, err := db.QueryContext(ctx, `SELECT n.id,n.project_id,n.connection_id,n.ip,a.id,extract(epoch from a.enrolled_at)::text`+gatewayInventory+` AND n.id=ANY($1::text[])`, ids)
	if err != nil {
		return partnerRoutes{}, ErrUnavailable
	}
	defer rows.Close()
	r.managed = make(map[string]gatewayRegistration, len(managed))
	for rows.Next() {
		var v partnerGateway
		var reg gatewayRegistration
		if rows.Scan(&v.Node, &v.Project, &v.Connection, &v.IP, &reg.agent, &reg.enrollment) != nil {
			return partnerRoutes{}, ErrUnavailable
		}
		g := byNode[v.Node]
		if g.Project != v.Project || g.Connection != v.Connection || g.IP != v.IP ||
			g.Agent != reg.agent || g.Enrollment != reg.enrollment {
			continue
		}
		if ips[g.IP] || r.byNode[g.Node].Node != "" {
			return partnerRoutes{}, ErrConflict
		}
		if !g.Active {
			r.pending = append(r.pending, g.Key)
			continue
		}
		v.Key = g.Key
		r.byNode[v.Node] = v
		r.managed[v.Node] = reg
	}
	if rows.Err() != nil {
		return partnerRoutes{}, ErrUnavailable
	}
	return r, nil
}

func (r partnerRoutes) preparing(key string) bool {
	for _, pending := range r.pending {
		if hmac.Equal([]byte(pending), []byte(key)) {
			return true
		}
	}
	return false
}

// Keep the registration and the grant in the same SQL snapshot. A node may
// have enrolled again since authentication, even on an unchanged IP.
func (r partnerRoutes) grantScope(ip string) (string, []any) {
	for node, reg := range r.managed {
		if g := r.byNode[node]; g.IP == ip {
			return ` AND EXISTS (SELECT 1` + gatewayInventory + ` AND n.ip=$3 AND n.project_id=$4 AND n.connection_id=$5
 AND n.id=$6 AND a.id=$7 AND extract(epoch from a.enrolled_at)::text=$8)`,
				[]any{g.Project, g.Connection, node, reg.agent, reg.enrollment}
		}
	}
	return "", nil
}

// ManagedPartnerGateways exposes only active additional routes, without keys.
func ManagedPartnerGateways(ctx context.Context, tx *sql.Tx, project, connection string, vault *secretstore.Service) (map[string]string, error) {
	r, err := managedRoutes(ctx, tx, vault)
	if err != nil {
		return nil, err
	}
	return r.gateways(project, connection), nil
}
