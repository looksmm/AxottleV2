package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2/internal/remnapage"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

// Only the host inventory chooses the DNS controller, domain and destination.
// A binding selects a registration on that destination. An unbound record
// retains a fresh version so a stale confirmation cannot survive bind/unbind.
type deliveryBinding struct {
	Origin     string `json:"origin,omitempty"`
	Prefix     string `json:"prefix,omitempty"`
	Version    string `json:"version"`
	Inventory  string `json:"inventory,omitempty"`
	Node       string `json:"node,omitempty"`
	Agent      string `json:"agent,omitempty"`
	Enrollment string `json:"enrollment,omitempty"`
	PanelURL   string `json:"panel_url,omitempty"`
}

type bindingNode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type bindingView struct {
	SetupNode string       `json:"setup_node,omitempty"`
	Prefix    string       `json:"prefix,omitempty"`
	Domain    string       `json:"domain"`
	Target    string       `json:"target"`
	Origin    string       `json:"origin"`
	Current   string       `json:"current"`
	Revision  string       `json:"revision"`
	Mode      string       `json:"mode"`
	State     string       `json:"state"`
	Node      *bindingNode `json:"node"`
	PanelURL  string       `json:"panel_url"`
	HasToken  bool         `json:"has_token"`
}

type bindingInput struct {
	Origin   string `json:"origin"`
	Prefix   string `json:"prefix"`
	Action   string `json:"action"`
	Revision string `json:"revision"`
	Domain   string `json:"domain"`
	Node     string `json:"node_id"`
	Token    string `json:"token"`
}

func bindingKey(c *subpage.Server) string {
	if c.SetupNode != "" {
		return "delivery.sub.v1." + remnapage.Hash([]string{c.Project, c.Connection, c.SetupNode})
	}
	return "delivery.target.v1." + remnapage.Hash([]string{c.Project, c.Connection})
}
func deliveryInventory(c *subpage.Server) string {
	return remnapage.Hash([]string{c.Project, c.Connection, c.Domain, c.Prefix, c.Origin, c.Target})
}
func pageSecret(c *subpage.Server, version string) string {
	return "subscription-page:" + remnapage.Hash([]string{c.Project, c.Connection, version})
}

type bindingReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readBinding(ctx context.Context, q bindingReader, c *subpage.Server) (deliveryBinding, error) {
	var b deliveryBinding
	var raw []byte
	err := q.QueryRowContext(ctx, "SELECT value_json FROM system_settings WHERE key=$1", bindingKey(c)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	if json.Unmarshal(raw, &b) != nil || len(b.Version) != 32 || b.Node == "" && (b.Agent != "" || b.PanelURL != "" || b.Enrollment != "" || b.Inventory != "") {
		return b, subpage.ErrInventory
	}
	return b, nil
}

// File-pinned registrations and inspection-only inventories remain independent
// of the panel editor. Never fall back to SSH when a saved binding is stale.
func effectiveServer(ctx context.Context, q bindingReader, c *subpage.Server) (*subpage.Server, error) {
	if c != nil && c.SetupRetired {
		return nil, subpage.ErrChanged
	}
	if c == nil || c.CheckOnly || c.TargetNodeID != "" {
		return c, nil
	}
	b, err := readBinding(ctx, q, c)
	if err != nil {
		return nil, err
	}
	if b.Node == "" {
		next := *c
		next.BindingRevision = b.Version
		return &next, nil
	}
	if c.SetupNode != "" {
		if c.SetupNode != b.Node || c.Origin != "" && (c.Origin != b.Origin || c.Prefix != b.Prefix) {
			return nil, subpage.ErrChanged
		}
		copy := *c
		copy.Origin, copy.Prefix = b.Origin, b.Prefix
		c = &copy
	}
	if b.Inventory != deliveryInventory(c) {
		return nil, subpage.ErrChanged
	}
	next, err := c.WithTarget(b.Node, b.Agent, b.Enrollment, b.Version, b.PanelURL)
	if err != nil {
		return nil, err
	}
	return &next, nil
}

// Bind the encrypted value to the exact registration and destination as well
// as its opaque storage ID. A changed connection URL cannot receive the token.
type pageCredential struct{ Scope, Token string }

func pageScope(c *subpage.Server) string {
	return remnapage.Hash([]string{deliveryInventory(c), c.TargetNodeID, c.TargetAgentID, c.TargetEnrollment, c.BindingRevision, c.BoundPanelURL})
}
func roleWire(ctx context.Context, tx *sql.Tx, vault *secretstore.Service, c *subpage.Server, install bool, base string) (json.RawMessage, error) {
	if !install || c.BoundPanelURL == "" {
		return c.DeliveryPayload(install, base)
	}
	if vault == nil || c.BoundPanelURL != c.PanelURL(base) {
		return nil, subpage.ErrInventory
	}
	raw, _, err := vault.WithTx(tx).Get(ctx, pageSecret(c, c.BindingRevision))
	var cred pageCredential
	if err != nil || json.Unmarshal(raw, &cred) != nil || cred.Scope != pageScope(c) {
		return nil, subpage.ErrInventory
	}
	return c.StoredDeliveryPayload(base, cred.Token)
}

func (a *APIPlane) bindingStatus(ctx context.Context, tx *sql.Tx, c *subpage.Server, current string) (bindingView, deliveryBinding, error) {
	view := bindingView{SetupNode: c.SetupNode, Domain: c.Domain, Target: c.Target, Origin: c.Origin, Current: current, Mode: "ssh", State: "missing"}
	b, err := readBinding(ctx, tx, c)
	if err != nil {
		return view, b, err
	}
	var base string
	err = tx.QueryRowContext(ctx, `SELECT api_url FROM remnawave_connections WHERE project_id=$1 AND id=$2 FOR SHARE`, c.Project, c.Connection).Scan(&base)
	if err != nil {
		return view, b, err
	}
	view.PanelURL = subscriptionPanelURL(*c, base)
	if c.PanelBinding {
		view.Mode = "pending"
	}
	if c.SetupNode != "" {
		if b.Node != "" && c.Origin == "" {
			copy := *c
			copy.Origin, copy.Prefix = b.Origin, b.Prefix
			c = &copy
		}
		view.Origin, view.Prefix = c.Origin, c.Prefix
	}
	if b.Node != "" {
		view.Mode = "agent"
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM secrets WHERE id=$1 AND kind='subscription_page')`, pageSecret(c, b.Version)).Scan(&view.HasToken)
		if err != nil {
			return view, b, err
		}
	}
	// No general node directory is exposed here. An ambiguous IP never selects
	// the first machine by accident.
	rows, err := tx.QueryContext(ctx, `SELECT n.id,n.name,coalesce(a.id,'') FROM nodes n LEFT JOIN agents a ON a.node_id=n.id
 WHERE n.project_id=$1 AND n.ip=$2 AND n.status<>'removed' ORDER BY n.id LIMIT 2 FOR SHARE OF n`, c.Project, c.Target)
	if err != nil {
		return view, b, err
	}
	var candidates int
	var node bindingNode
	var agent string
	for rows.Next() {
		candidates++
		if err = rows.Scan(&node.ID, &node.Name, &agent); err != nil {
			rows.Close()
			return view, b, err
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return view, b, err
	}
	var enrollment string
	if candidates == 1 {
		view.Node = &node
		if agent != "" {
			probe := *c
			probe.TargetNodeID, probe.TargetAgentID = node.ID, agent
			tgt, err := lockRoleTarget(ctx, tx, &probe)
			if err != nil {
				return view, b, err
			}
			enrollment = tgt.enrollment
			view.State = tgt.State
			if _, err := c.WithTarget(node.ID, agent, enrollment, "check", view.PanelURL); (err != nil && (c.SetupNode == "" || c.Origin != "")) || (c.SetupNode != "" && c.SetupNode != node.ID) {
				view.State = "mismatch"
			}
		}
	}
	if c.SetupRetired || candidates > 1 || view.PanelURL == "" || b.Node != "" && (!view.HasToken || b.Inventory != deliveryInventory(c) || b.Node != node.ID || b.Agent != agent || b.Enrollment != enrollment || b.PanelURL != view.PanelURL) {
		view.State = "mismatch"
	}
	busy, err := roleJobsBusy(ctx, tx, node.ID, b.Node)
	if err != nil {
		return view, b, err
	}
	switch {
	case current == "" && c.SetupNode == "":
		view.State = "unavailable"
	case current == c.Target:
		view.State = "active"
	case busy:
		view.State = "busy"
	}
	view.Revision = remnapage.Hash([]any{c, b, view, agent, enrollment})
	if b.Node == "" && view.State == "ready" {
		b = deliveryBinding{Inventory: deliveryInventory(c), Node: node.ID, Agent: agent, Enrollment: enrollment, PanelURL: view.PanelURL}
	}
	return view, b, nil
}

func (a *APIPlane) editDeliveryBinding(w http.ResponseWriter, r *http.Request, op *Operator, c *subpage.Server) {
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	if c == nil || c.CheckOnly || c.TargetNodeID != "" || a.Secrets == nil || a.agents == nil {
		fail(409, "Привязка агента недоступна для этих настроек Core.")
		return
	}
	write := r.Method == "POST"
	var in bindingInput
	if write {
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 12<<10))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF || len(in.Revision) != 64 || in.Domain != c.Domain ||
			(in.Action != "bind" && in.Action != "unbind") || in.Action == "unbind" && (in.Token != "" || in.Node != "") {
			fail(400, "Проверьте домен и подтверждение привязки.")
			return
		}
		if in.Action == "bind" && (!agentIDPattern.MatchString(in.Node) || !subpage.ValidPageToken(in.Token)) {
			fail(422, "Укажите ноду и отдельный токен Subscription Page.")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	if write {
		if _, err := lockDelivery(ctx, tx, bindingKey(c)); err != nil {
			fail(409, "Уже выполняется изменение сервера выдачи.")
			return
		}
	}
	current := a.deliveryCurrent(ctx, c)
	var fresh *subpage.Server
	if c.SetupNode != "" {
		fresh, err = setupDeliveryServer(ctx, tx, c.Project, c.Connection, c.SetupNode)
	} else {
		fresh, err = subpage.LoadServer(c.Project, c.Connection)
	}
	if err != nil || fresh == nil || fresh.SetupNode != c.SetupNode || fresh.SetupRetired != c.SetupRetired || remnapage.Hash(fresh) != remnapage.Hash(c) {
		fail(409, "Обновите настройки сервера выдачи.")
		return
	}
	view, b, err := a.bindingStatus(ctx, tx, c, current)
	if err != nil {
		storageFailure(w)
		return
	}
	actor, _, ok := a.authenticateOperator(r.WithContext(ctx), tx)
	if !ok || actor.ID != op.ID || !actor.IsBootstrapSuperuser || !actor.allowsResource(r, c.Project) {
		fail(403, "Доступ к настройкам изменился.")
		return
	}
	if !write {
		writeJSON(w, 200, map[string]any{"project_id": c.Project, "connection_id": c.Connection, "binding": view})
		return
	}
	if current == "" && c.SetupNode == "" {
		fail(502, "Не удалось проверить действующий адрес домена.")
		return
	}
	if c.SetupNode == "" && current != c.Origin || view.Revision != in.Revision || view.State == "busy" || in.Action == "bind" && (view.Mode == "agent" || view.State != "ready" || in.Node != b.Node) || in.Action == "unbind" && view.Mode != "agent" {
		fail(409, "Состояние сервера изменилось. Повторите проверку.")
		return
	}
	nodeID := b.Node
	version := randomHex(16)
	if in.Action == "bind" {
		if c.SetupNode != "" {
			if c.Origin == "" {
				c.Origin, c.Prefix = in.Origin, in.Prefix
			} else if c.Origin != in.Origin || c.Prefix != in.Prefix {
				fail(409, "Настройки исходного сервера изменились.")
				return
			}
			b.Origin, b.Prefix, b.Inventory = c.Origin, c.Prefix, deliveryInventory(c)
		} else if in.Origin != "" || in.Prefix != "" {
			fail(400, "Параметры исходного сервера задаёт контроллер.")
			return
		}
		b.Version = version
		bound, err := c.WithTarget(b.Node, b.Agent, b.Enrollment, version, b.PanelURL)
		if err != nil {
			fail(422, "Проверьте адрес Remnawave.")
			return
		}
		data, _ := json.Marshal(pageCredential{Scope: pageScope(&bound), Token: in.Token})
		if err := a.Secrets.WithTx(tx).Put(ctx, pageSecret(c, version), "subscription_page", data, nil); err != nil {
			storageFailure(w)
			return
		}
	} else {
		b = deliveryBinding{Version: version}
	}
	raw, _ := json.Marshal(b)
	_, err = tx.ExecContext(ctx, `INSERT INTO system_settings(key,value_json,updated_at) VALUES($1,$2::jsonb,clock_timestamp())
 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=excluded.updated_at`, bindingKey(c), raw)
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,resource_name,status,metadata_json)
 VALUES('admin',$1,$2,'remnawave_connection',$3,$4,'ok',jsonb_build_object('project_id',$5::text,'node_id',$6::text))`,
			actor.Username, "subscription_server."+in.Action, c.Connection, c.Domain, c.Project, nodeID)
	}
	if err != nil || tx.Commit() != nil {
		storageFailure(w)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// A role check can run on a different Core and finish a minute later. Verify
// the selected destination and current owner again before handing DNS to it.
func (a *APIPlane) confirmDeliveryMove(ctx context.Context, r *http.Request, owner string, c *subpage.Server) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	base, err := subpage.LoadServer(c.Project, c.Connection)
	if err != nil || base == nil {
		return subpage.ErrChanged
	}
	current, err := effectiveServer(ctx, tx, base)
	if err != nil || current == nil || remnapage.Hash(current) != remnapage.Hash(c) || current.BindingRevision != c.BindingRevision {
		return subpage.ErrChanged
	}
	tgt, err := lockRoleTarget(ctx, tx, current)
	if err != nil || tgt.State != "ready" || tgt.enrollment != c.TargetEnrollment {
		return subpage.ErrChanged
	}
	if c.BoundPanelURL == "" {
		// A file-based target also pins its API URL outside the editable connection.
		if _, err := current.DeliveryPayload(true, tgt.base); err != nil {
			return subpage.ErrChanged
		}
	}
	op, _, ok := a.authenticateOperator(r.WithContext(ctx), tx)
	if !ok || op.ID != owner || !op.IsBootstrapSuperuser || !op.allowsResource(r, c.Project) {
		return subpage.ErrChanged
	}
	return nil
}
