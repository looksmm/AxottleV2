package nativeengine

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2/internal/subpage"
)

// Only the Core's own Remnawave cache has a known upstream. An independent
// SUB must connect to that HTTPS origin, never to the Core's loopback port.
func subscriptionPanelURL(s subpage.Server, base string) string {
	if strings.HasPrefix(base, "http://") {
		listener := strings.TrimSpace(os.Getenv("AXOTTLE_REMNAWAVE_CACHE_LISTEN"))
		local := strings.TrimSuffix(strings.TrimSuffix(base, "/"), "/api")
		if listener == "" || local != "http://"+listener || !setupPanelURL(base, listener) {
			return ""
		}
		base = strings.TrimSpace(os.Getenv("AXOTTLE_REMNAWAVE_CACHE_UPSTREAM"))
	}
	return s.PanelURL(base)
}

type setupDeliveryNode struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Connection string `json:"connection_id"`
}

func canSetupDelivery(op *Operator) bool {
	return op.IsBootstrapSuperuser && op.Can("nodes.operate") && op.Can("nodes.view") &&
		op.Can("settings.manage") && op.Can("subscription_page.view") && op.Can("subscription_page.deploy") && op.Can("remnawave.manage")
}

func (a *APIPlane) deliveryNodes(ctx context.Context, project string) ([]setupDeliveryNode, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT id,name,connection_id FROM nodes WHERE project_id=$1 AND status='active'
 AND node_type='subscription' AND runtime_mode='subscription_page' AND management_mode='axottle_managed'
 AND connection_id IS NOT NULL ORDER BY name,id`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []setupDeliveryNode
	for rows.Next() {
		var n setupDeliveryNode
		if err := rows.Scan(&n.ID, &n.Name, &n.Connection); err != nil {
			return nil, err
		}
		result = append(result, n)
	}
	return result, rows.Err()
}

func (a *APIPlane) deliveryCurrent(ctx context.Context, c *subpage.Server) string {
	if c == nil || c.CheckOnly || c.SetupNode != "" {
		return ""
	}
	var current string
	var err error
	if a.bindingOrigin != nil {
		current, err = a.bindingOrigin(ctx, *c)
	} else {
		current, err = c.BindingOrigin(ctx)
	}
	if err != nil || current != c.Origin && current != c.Target {
		return ""
	}
	return current
}

func (a *APIPlane) setupDeliveryOverview(w http.ResponseWriter, r *http.Request, project, conn string, c *subpage.Server) {
	ctx, cancel := context.WithTimeout(r.Context(), 22*time.Second)
	defer cancel()
	var domain, target, origin, prefix, base string
	var active *bool
	if err := a.db.QueryRowContext(ctx, "SELECT api_url FROM remnawave_connections WHERE project_id=$1 AND id=$2", project, conn).Scan(&base); err != nil {
		storageFailure(w)
		return
	}
	available := a.Secrets != nil && a.agents != nil && subscriptionPanelURL(subpage.Server{}, base) != ""
	if c != nil {
		domain, target, origin, prefix = c.Domain, c.Target, c.Origin, c.Prefix
		available = available && !c.CheckOnly
		if current := a.deliveryCurrent(ctx, c); current != "" {
			onTarget := current == target
			active = &onTarget
		}
	}
	writeJSON(w, 200, map[string]any{"project_id": project, "connection_id": conn, "domain": domain, "target": target, "origin": origin, "prefix": prefix, "active": active, "target_reserved": c != nil && c.TargetNodeID != "", "available": available})
}

// Never let a fresh installation replace either live endpoint. The existing
// controller may explicitly designate an unused standby for this project.
func (a *APIPlane) validateSubscriptionSetup(ctx context.Context, project, conn, domain, ip string) error {
	if !subpage.ValidServerIP(ip) || domain != "" && !subpage.ValidServerDomain(domain) {
		return errors.New("Укажите публичный IPv4 и домен сервера подписок.")
	}
	c, err := subpage.ConfiguredServer()
	if err != nil {
		return err
	}
	if c != nil {
		same := c.Project == project && c.Connection == conn
		if ip == c.Origin || same && c.CheckOnly || !same && domain == c.Domain {
			return errors.New("Для установки SUB нужна отдельная свободная машина и доступное подключение.")
		}
		if ip == c.Target && (!same || c.TargetNodeID != "" || domain != c.Domain || a.deliveryCurrent(ctx, c) != c.Origin) {
			return errors.New("Этот адрес занят выдачей или её состояние не подтверждено. Откройте «Сервер выдачи».")
		}
	}
	var base string
	var claimed bool
	err = a.db.QueryRowContext(ctx, `SELECT api_url,$3::text<>'' AND EXISTS(SELECT FROM franchise_claims WHERE resource='host:'||$3)
 FROM remnawave_connections WHERE project_id=$1 AND id=$2`, project, conn, domain).Scan(&base, &claimed)
	if err != nil || subscriptionPanelURL(subpage.Server{Domain: domain}, base) == "" {
		return errors.New("Проверьте HTTPS-адрес подключения Remnawave и домен выдачи.")
	}
	if claimed {
		return errors.New("Домен партнёра подключается в разделе «Франшизы». Выберите основной домен выдачи.")
	}
	return nil
}

// An independent SUB node is not a DNS controller. Only the authenticated
// node inventory chooses its address, project, connection and domain.
func setupDeliveryServer(ctx context.Context, q bindingReader, project, conn, node string) (*subpage.Server, error) {
	var c subpage.Server
	if !agentIDPattern.MatchString(node) {
		return nil, subpage.ErrInventory
	}
	err := q.QueryRowContext(ctx, `SELECT project_id,connection_id,ip,domain FROM nodes
 WHERE id=$1 AND node_type='subscription' AND runtime_mode='subscription_page'
 AND management_mode='axottle_managed' AND status='active' AND remnawave_node_id IS NULL
 AND NOT EXISTS (SELECT FROM franchise_claims WHERE resource='host:'||nodes.domain)`, node).Scan(&c.Project, &c.Connection, &c.Target, &c.Domain)
	if err != nil || c.Project == "" || c.Connection == "" || (project != "" && c.Project != project) || (conn != "" && c.Connection != conn) ||
		!subpage.ValidServerDomain(c.Domain) || !subpage.ValidServerIP(c.Target) {
		return nil, subpage.ErrChanged
	}
	file, err := subpage.ConfiguredServer()
	if err != nil {
		return nil, err
	}
	if file != nil {
		same := file.Project == c.Project && file.Connection == c.Connection
		if file.Origin == c.Target || !same && file.Domain == c.Domain || same && file.CheckOnly {
			return nil, subpage.ErrChanged
		}
		if file.Target == c.Target {
			if !same || c.Domain != file.Domain || (file.TargetNodeID != "" && file.TargetNodeID != node) {
				return nil, subpage.ErrChanged
			}
			// A promotion changes the main binding key. Keep the superseded
			// setup binding reachable for detachment, never for a new job.
			c.SetupNode = node
			b, err := readBinding(ctx, q, &c)
			if err != nil {
				return nil, err
			}
			if b.Node == "" {
				return file, nil
			}
			c.PanelBinding, c.SetupRetired = true, true
			return &c, nil
		}
		if same && file.Domain == c.Domain {
			c.Origin, c.Prefix = file.Origin, file.Prefix
		}
	}
	c.PanelBinding = true
	c.SetupNode = node
	return &c, nil
}

// Re-resolve the exact scope at dispatch and completion. A lost or changed
// SUB binding must never fall back to the main delivery credentials.
func roleTaskServer(ctx context.Context, tx *sql.Tx, id, node string) (*subpage.Server, error) {
	var setup bool
	if err := tx.QueryRowContext(ctx, `SELECT payload_json @> '{"setup_node":true}' FROM agent_tasks WHERE id=$1 AND node_id=$2 AND created_by='axottle-delivery'`, id, node).Scan(&setup); err != nil {
		return nil, err
	}
	var c *subpage.Server
	var err error
	if setup {
		c, err = setupDeliveryServer(ctx, tx, "", "", node)
		if err != nil || c.SetupNode != node {
			return nil, subpage.ErrChanged
		}
	} else {
		c, err = subpage.ConfiguredServer()
	}
	if err != nil {
		return nil, err
	}
	return effectiveServer(ctx, tx, c)
}
