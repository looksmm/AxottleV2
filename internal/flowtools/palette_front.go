package flowtools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/looksmm/axottle/internal/flowconfig"
)

// The wire order also defines the hash checked by the installed v1 agent.
type haBackend struct {
	Weight      int    `json:"weight,omitempty"`
	Backup      bool   `json:"backup,omitempty"`
	TargetBlock string `json:"target_block_id"`
	Type        string `json:"target_type"`
	Node        string `json:"target_node_id,omitempty"`
	Address     string `json:"address"`
	Port        int    `json:"port"`
}
type haContribution struct {
	Additional []int  `json:"compatibility_ports,omitempty"`
	Upload     int64  `json:"upload_mbps,omitempty"`
	Download   int64  `json:"download_mbps,omitempty"`
	Block      string `json:"block_id"`
	Bind       string `json:"bind_address"`
	Advertise  string `json:"advertise_address"`
	Port       int    `json:"listen_port"`
	Source     string `json:"source_address,omitempty"`
	Balance    string `json:"balance"`
	Health     struct {
		Enabled  bool `json:"enabled"`
		Interval int  `json:"interval_ms"`
		Fall     int  `json:"fall"`
		Rise     int  `json:"rise"`
	} `json:"health_check"`
	MaxConnections int         `json:"max_connections,omitempty"`
	Backends       []haBackend `json:"backends"`
}

func (a *paletteCompiler) fronts(in *dcCompileInput) {
	nodes, from, to := indexGraph(in.Blocks, in.Edges)
	a.haIDs = map[string]string{}
	for _, b := range in.Blocks {
		if b.Type == "l4_relay" {
			a.haIDs[b.ID] = stringVal(b.Data["haproxy_resource_id"])
		}
	}
	used := map[string]bool{}
	for _, b := range in.Blocks {
		if b.Type != "external_ingress" && b.Type != "l4_relay" {
			continue
		}
		if len(to[b.ID]) != 1 || len(from[b.ID]) != 1 {
			a.fail(b.ID, "Соедините точку выдачи с блоком и выберите один следующий блок.")
			continue
		}
		if !flowconfig.PlainFrontEdge(to[b.ID][0]) || !flowconfig.PlainFrontEdge(from[b.ID][0]) {
			a.fail(b.ID, "На связях до входной ноды нельзя задавать условия маршрутизации.")
			continue
		}
		if nodes[to[b.ID][0].SourceBlockID].Type != "gateway_root" {
			continue
		}
		cur := b
		var chain []dcBlock
		for cur.Type == "l4_relay" && !used[cur.ID] && len(from[cur.ID]) == 1 && len(to[cur.ID]) == 1 {
			used[cur.ID] = true
			chain = append(chain, cur)
			cur = nodes[from[cur.ID][0].TargetBlockID]
		}
		if b.Type == "external_ingress" {
			used[b.ID] = true
			cur = nodes[from[b.ID][0].TargetBlockID]
		}
		ids := sliceStrings(cur.Data["assigned_node_ids"])
		if (cur.Type != "entry_node" && cur.Type != "transit_node") || len(to[cur.ID]) != 1 || len(ids) != 1 || stringVal(cur.Data["node_group_id"]) != "" || wantsHysteria(cur.Data) {
			a.fail(b.ID, "Нужна одна принимающая TCP-нода без параллельного входа.")
			continue
		}
		target := in.Nodes[ids[0]]
		adv, _ := cur.Data["advanced"].(map[string]any)
		port := intVal(adv["port"])
		if port == 0 {
			port = 443
		}
		if target.ID == "" || port < 1 || port > 65535 || len(a.plan.Fronts[ids[0]]) != 0 {
			a.fail(b.ID, "Проверьте назначение и порт принимающей ноды.")
			continue
		}
		if cur.Type == "transit_node" {
			// A public listener terminating this chain is a client entry. Its
			// original transit block and its ID survive graph/restore round trips.
			for i, n := range in.Blocks {
				if n.ID == cur.ID {
					in.Blocks[i].Type = "entry_node"
				}
			}
		}
		a.plan.ViaEntry = true
		if b.Type == "external_ingress" {
			address := strings.TrimSpace(stringVal(b.Data["address"]))
			p := intVal(b.Data["port"])
			if !flowconfig.Endpoint(address, p) {
				a.fail(b.ID, "Задайте публичный IP или домен без https:// и порт от 1 до 65535.")
				continue
			}
			a.plan.Fronts[target.ID] = []frontDoor{{b.ID, address, p, port}}
			continue
		}
		back := []haBackend{{TargetBlock: cur.ID, Type: cur.Type, Node: target.ID, Address: firstNonEmpty(target.IP, target.Domain), Port: port}}
		occupied := map[string]bool{target.ID: true}
		for i := len(chain) - 1; i >= 0; i-- {
			var err error
			back, err = a.hop(chain[i], back, in.Nodes, occupied)
			if err != nil {
				a.fail(chain[i].ID, err.Error())
				break
			}
		}
		for _, v := range back {
			a.plan.Fronts[target.ID] = append(a.plan.Fronts[target.ID], frontDoor{b.ID, v.Address, v.Port, port})
		}
		if len(back) > 1 {
			a.fail(b.ID, "Для публичного входа выберите один сервер HAProxy, а пул разместите за ним.")
		}
	}
	for _, b := range in.Blocks {
		if (b.Type == "external_ingress" || b.Type == "l4_relay") && !used[b.ID] {
			a.fail(b.ID, "Начните цепочку с точки выдачи. Проверьте связи и исключите кольца.")
		}
	}
}

func (a *paletteCompiler) hop(b dcBlock, back []haBackend, nodes map[string]nodeMeta, used map[string]bool) ([]haBackend, error) {
	bad := errors.New("Выберите сервер и порт или пул HAProxy из текущего проекта.")
	id := stringVal(b.Data["haproxy_resource_id"])
	var h flowconfig.HASpec
	if json.Unmarshal(a.park.HA[id].Spec, &h) != nil {
		return nil, bad
	}
	members := []flowconfig.HALink{{Instance: id, Listener: stringVal(b.Data["haproxy_listener_id"])}}
	if h.Pool != nil {
		members = h.Pool.Members
	}
	if len(members) == 0 || len(members) > 128 || len(back) == 0 {
		return nil, bad
	}
	var next []haBackend
	for _, member := range members {
		var sp flowconfig.HASpec
		if json.Unmarshal(a.park.HA[member.Instance].Spec, &sp) != nil || sp.Instance == nil {
			return nil, bad
		}
		ins := sp.Instance
		if used[ins.Node] || nodes[ins.Node].ID == "" {
			return nil, errors.New("Проверьте ноды HAProxy. Сервер не должен повторяться в цепочке.")
		}
		used[ins.Node] = true
		var l flowconfig.HALink
		for _, v := range ins.Listeners {
			if v.ID == member.Listener && v.ID != "" {
				l = v
				break
			}
		}
		if l.Port == 0 {
			l.Port = l.ListenPort
		}
		l.Address = firstNonEmpty(l.Address, l.Advertise, ins.Address, nodes[ins.Node].IP)
		l.Bind = firstNonEmpty(l.Bind, "0.0.0.0")
		bind, e := netip.ParseAddr(l.Bind)
		if e != nil || bind.Zone() != "" || !flowconfig.Endpoint(l.Address, l.Port) {
			return nil, bad
		}
		if l.Source != "" {
			if ip, e := netip.ParseAddr(l.Source); e != nil || ip.Zone() != "" {
				return nil, bad
			}
		}
		for _, prior := range a.plan.HA[ins.Node] {
			if prior.Port == l.Port {
				return nil, errors.New("Порт HAProxy уже используется другим блоком.")
			}
		}
		c := haContribution{Block: b.ID, Bind: l.Bind, Advertise: l.Address, Port: l.Port, Source: l.Source, Balance: "leastconn", MaxConnections: l.Max, Upload: l.Shaping.Upload, Download: l.Shaping.Download, Backends: back}
		c.Health.Enabled = true
		c.Health.Interval = 3000
		c.Health.Fall = 3
		c.Health.Rise = 2
		if len(back) != 0 && back[0].Type == "l4_relay" {
			var child flowconfig.HASpec
			if json.Unmarshal(a.park.HA[a.haIDs[back[0].TargetBlock]].Spec, &child) == nil && child.Pool != nil {
				if child.Pool.Balance != "" {
					c.Balance = child.Pool.Balance
				}
				if child.Pool.Interval > 0 {
					c.Health.Interval = child.Pool.Interval
				}
				if child.Pool.Fall > 0 {
					c.Health.Fall = child.Pool.Fall
				}
				if child.Pool.Rise > 0 {
					c.Health.Rise = child.Pool.Rise
				}
			}
		}
		a.plan.HA[ins.Node] = append(a.plan.HA[ins.Node], c)
		next = append(next, haBackend{TargetBlock: b.ID, Type: "l4_relay", Node: ins.Node, Address: l.Address, Port: l.Port, Weight: member.Weight, Backup: member.Backup})
	}
	return next, nil
}

func haDigest(c []haContribution) string {
	raw, _ := json.Marshal(c)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// Only the latest applied version owns listeners, never a draft or an old plan.
func activeHANodes(ctx context.Context, db parkReader, project, flow string) ([]string, error) {
	var raw []byte
	err := db.QueryRowContext(ctx, `SELECT coalesce(jsonb_agg(DISTINCT x.id ORDER BY x.id),'[]')
		FROM connection_bundles b JOIN flow_generated_resources g ON b.id=g.bundle_id AND g.version_id=b.active_version_id
		CROSS JOIN LATERAL jsonb_array_elements_text(g.metadata_json->'ha_nodes') x(id)
		WHERE b.id=$1 AND b.project_id=$2`, flow, project).Scan(&raw)
	if err != nil {
		return nil, err
	}
	var ids []string
	if err := json.Unmarshal(raw, &ids); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if !identifier.MatchString(id) {
			return nil, errors.New("Некорректный идентификатор сервера HAProxy.")
		}
	}
	return ids, nil
}

type haTransaction struct {
	call           func(string, string, any, any) error
	flow, revision string
	pending        map[string]map[string]any
}

func (s *LocalReality) beginHA(r *http.Request, read Reader, p compiledPlanDoc, previous []string) (*haTransaction, error) {
	tx := &haTransaction{flow: p.BundleID, revision: p.Revision, pending: map[string]map[string]any{}}
	tx.call = func(node, kind string, payload, result any) error {
		req := r
		if kind == "rollback" {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 80*time.Second)
			defer cancel()
			req = r.WithContext(ctx)
		}
		return s.nodeTask(req, read, cascadeGrant{Node: node, Name: "HAProxy"}, "haproxy."+kind, payload, result)
	}
	err := tx.start(p.Palette.HA, previous)
	if err != nil {
		return nil, errors.Join(err, tx.finish("rollback"))
	}
	return tx, nil
}
func (tx *haTransaction) start(plans map[string][]haContribution, previous []string) error {
	jobs := map[string]map[string]any{}
	for _, id := range append(slices.Sorted(maps.Keys(plans)), previous...) {
		if jobs[id] != nil {
			continue
		}
		c := plans[id]
		if c == nil {
			c = []haContribution{}
		}
		job := map[string]any{"flow_id": tx.flow, "revision": tx.revision, "schema_version": 1, "desired_hash": haDigest(c), "contributions": c, "rollback_after_seconds": 900}
		var status struct{ Installed bool }
		if e := tx.call(id, "status", map[string]any{"schema_version": 1}, &status); e != nil {
			return e
		}
		if !status.Installed && len(c) > 0 {
			if e := tx.call(id, "install", map[string]any{"schema_version": 1}, &status); e != nil {
				return e
			}
			if !status.Installed {
				return errors.New("Агент не подтвердил установку HAProxy.")
			}
		}
		var inspect struct{ Ready bool }
		if e := tx.call(id, "inspect", job, &inspect); e != nil {
			return e
		}
		if !inspect.Ready {
			return errors.New("Проверьте установку HAProxy и занятость порта.")
		}
		jobs[id] = job
	}
	for _, id := range slices.Sorted(maps.Keys(jobs)) {
		job := jobs[id]
		var out struct {
			Verified bool
			Token    string `json:"transaction_token"`
			Hash     string `json:"applied_hash"`
		}
		if e := tx.call(id, "apply", job, &out); e != nil {
			return e
		}
		if out.Token != "" {
			tx.pending[id] = map[string]any{"flow_id": tx.flow, "schema_version": 1, "desired_hash": job["desired_hash"], "transaction_token": out.Token}
		}
		if !out.Verified || out.Token == "" || out.Hash != job["desired_hash"] {
			return errors.New("Агент не подтвердил конфигурацию HAProxy.")
		}
	}
	return nil
}
func (tx *haTransaction) finish(action string) error {
	var result error
	for _, id := range slices.Sorted(maps.Keys(tx.pending)) {
		var ack map[string]bool
		e := tx.call(id, action, tx.pending[id], &ack)
		if e == nil && (action == "commit" && ack["committed"] || action == "rollback" && ack["rolled_back"]) {
			delete(tx.pending, id)
			continue
		}
		if e == nil {
			e = errors.New("HAProxy не подтвердил операцию " + action)
		}
		result = errors.Join(result, e)
	}
	return result
}
