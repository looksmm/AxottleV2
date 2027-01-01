package flowtools

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
)

// Per-apply snapshots. Profile names alone never establish ownership.
type profileGuard struct {
	starter     *firstEntry
	restoreSite *siteReturn
	meta        nodeMeta
	pending     bool
	beforeBind  func() error
	node        remnaNode
	live        remnaConfigProfile
}

func (c *remnawaveClient) inspectBindings(ctx context.Context, db *sql.DB, project, conn string, nodes map[string]nodeMeta, plans ...*compiledProfile) error {
	c.bindings = make(map[string]*profileGuard)
	for _, plan := range plans {
		if plan == nil {
			continue
		}
		for _, id := range plan.NodeIDs {
			if c.bindings[id] != nil {
				continue
			}
			n := nodes[id]
			remote, err := c.boundNode(ctx, n)
			if err != nil {
				return err
			}
			g, err := c.guardBinding(ctx, db, project, conn, n, remote, plan.Role)
			if err != nil {
				return err
			}
			c.bindings[id] = g
		}
	}
	return nil
}

func (c *remnawaveClient) boundNode(ctx context.Context, n nodeMeta) (remnaNode, error) {
	if n.RemnawaveNodeID == "" {
		return remnaNode{}, fmt.Errorf("Нода %s не привязана к Remnawave", n.Name)
	}
	remote, err := c.getNode(ctx, n.RemnawaveNodeID)
	if err != nil || remote.UUID != n.RemnawaveNodeID || remote.ConfigProfile.ActiveInbounds == nil {
		return remnaNode{}, fmt.Errorf("Не удалось подтвердить действующие входы %s в Remnawave. Повторите проверку", n.Name)
	}
	return remote, nil
}

func (c *remnawaveClient) guardBinding(ctx context.Context, db *sql.DB, project, conn string, n nodeMeta, remote remnaNode, role string) (*profileGuard, error) {
	id := n.ID
	var owned bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM connection_bundles b JOIN flow_generated_resources r ON r.bundle_id=b.id AND b.active_version_id=r.version_id
 WHERE b.project_id=n.project_id AND r.ownership='managed_by_flow_builder' AND r.resource_type='remnawave_config_profile'
 AND r.metadata_json->>'node_id'=n.id AND coalesce(r.metadata_json->>'connection_id',n.connection_id)=n.connection_id
 AND r.resource_id=$5)
 FROM nodes n WHERE n.project_id=$1 AND n.connection_id=$2 AND n.id=$3 AND n.remnawave_node_id=$4
 AND n.status='active' AND n.management_mode IN ('managed','axottle_managed')`, project, conn, id, remote.UUID, remote.ConfigProfile.ActiveConfigProfileUUID).Scan(&owned)
	if err != nil {
		return nil, fmt.Errorf("Проверьте привязку агента %s к проекту и подключению Remnawave", n.Name)
	}

	var receipt profileReceipt
	if !owned {
		receipt, err = c.journal.lookup(ctx, id, remote)
		if err != nil {
			return nil, fmt.Errorf("%s · %w", n.Name, err)
		}
	}
	if x, ok := c.first[id]; ok && receipt.Profile == "" {
		if owned || (role == "transit") != x.Transit {
			return nil, fmt.Errorf("%s · назначение ноды изменилось", n.Name)
		}
		actual, cid, e := wizardEntry(ctx, db, project, n)
		actual.Hash, actual.Site, actual.Transit = x.Hash, x.Site, x.Transit
		if !x.Transit && !x.CDN {
			actual.Direct = x.Direct
		}
		actual.CDN = !x.Transit && n.CDN.Valid(n.ID, n.Domain)
		if e != nil || cid != conn || x != actual || x.Hash == "" || !x.Transit && !x.CDN && !x.Direct.present() && (x.Version == "" || x.Site.Revision == "") {
			return nil, fmt.Errorf("%s · параметры установки изменились. Пересоберите план", n.Name)
		}
		if _, e = x.verify(ctx, c, remote, n); e != nil {
			return nil, fmt.Errorf("%s · %w", n.Name, e)
		}
		return &profileGuard{node: remote, starter: &x, meta: n, pending: true}, nil
	}
	g, err := c.inspectProfile(ctx, n.Name, remote, owned || receipt.Profile != "")
	if err != nil {
		return nil, err
	}
	g.meta = n
	if err := g.checkSiteHeaders(g.live.Config); err != nil {
		return nil, err
	}
	if receipt.Profile != "" {
		proof, e := profileProof(conn, remote, g.live)
		if e != nil || !reflect.DeepEqual(proof, receipt) {
			return nil, fmt.Errorf("%s · профиль изменён после прерванного применения. Проверьте привязку в Remnawave", n.Name)
		}
	}
	g.pending = !owned
	return g, nil
}

func (c *remnawaveClient) inspectProfile(ctx context.Context, name string, n remnaNode, owned bool) (*profileGuard, error) {
	g := &profileGuard{node: n}
	cfg := n.ConfigProfile
	if cfg.ActiveInbounds == nil {
		return nil, errors.New("нет списка активных входов")
	}
	if !owned {
		if len(cfg.ActiveInbounds) > 0 {
			return nil, fmt.Errorf("%s · В профиле вне управления Flow активных входов — %d. Сначала перенесите их или выберите свободную ноду. Применение остановлено до изменения профилей", name, len(cfg.ActiveInbounds))
		}
		return g, nil
	}
	p, err := c.getConfigProfile(ctx, cfg.ActiveConfigProfileUUID)
	if err != nil || p.UUID == "" || p.UUID != cfg.ActiveConfigProfileUUID || !isAxottleManagedProfileName(p.Name) || p.Config == nil {
		return nil, fmt.Errorf("Не удалось подтвердить управляемый профиль %s. Проверьте назначение в Remnawave", name)
	}
	g.live = p
	if !g.preserves(p.Config) {
		return nil, fmt.Errorf("Список активных входов %s расходится с профилем", name)
	}
	return g, nil
}

func (g *profileGuard) preserves(config map[string]any) bool {
	for _, active := range g.node.ConfigProfile.ActiveInbounds {
		if active.UUID == "" || active.Tag == "" || findInboundUUID(g.live.Inbounds, active.Tag) != active.UUID || !profileContainsInboundTag(config, active.Tag) {
			return false
		}
	}
	return true
}

func inboundIDs(n remnaNode) []string {
	var ids []string
	for _, in := range n.ConfigProfile.ActiveInbounds {
		ids = append(ids, in.UUID)
	}
	slices.Sort(ids)
	return ids
}

func sameBinding(a, b remnaNode) bool {
	return a.UUID == b.UUID && a.ConfigProfile.ActiveInbounds != nil && b.ConfigProfile.ActiveInbounds != nil && a.ConfigProfile.ActiveConfigProfileUUID == b.ConfigProfile.ActiveConfigProfileUUID && slices.Equal(inboundIDs(a), inboundIDs(b))
}

// Validation and binding must agree on which inbounds will actually run.
// Existing manually disabled inbounds stay disabled.
func (g *profileGuard) willEnable(tag string) bool {
	id := findInboundUUID(g.live.Inbounds, tag)
	return id == "" || slices.ContainsFunc(g.node.ConfigProfile.ActiveInbounds, func(in remnaInboundRef) bool {
		return in.UUID == id
	})
}

// Refuse to overwrite a changed binding. Check the actual result even when
// the PATCH response was lost. Restore only our own unchanged profile write.
func (c *remnawaveClient) saveBoundProfile(ctx context.Context, g *profileGuard, name string, config map[string]any) (remnaConfigProfile, error) {
	var zero remnaConfigProfile
	drift := errors.New("назначение или активные входы изменились, нужна повторная сверка")
	if g == nil || (g.starter == nil && !g.preserves(config)) || (g.starter != nil && !g.canReplace(config)) {
		return zero, drift
	}
	if err := g.checkSiteHeaders(config); err != nil {
		return zero, err
	}
	before, err := c.getNode(ctx, g.node.UUID)
	if err != nil || !sameBinding(before, g.node) {
		return zero, drift
	}
	var saved remnaConfigProfile
	old := g.live
	if old.UUID != "" {
		p, e := c.getConfigProfile(ctx, old.UUID)
		if e != nil || p.UUID != old.UUID || p.Name != old.Name || !reflect.DeepEqual(p.Config, old.Config) {
			return zero, drift
		}
		saved, err = c.patchConfigProfile(ctx, old.UUID, config)
	} else {
		// A collision with an unattached profile must not be resolved by patching it.
		saved, err = c.createConfigProfile(ctx, name, config)
	}
	if err != nil {
		return zero, err
	}
	if saved.UUID == "" || (old.UUID != "" && old.UUID != saved.UUID) {
		return zero, drift
	}
	if len(saved.Inbounds) == 0 || (g.starter != nil && saved.Config == nil) {
		id := saved.UUID
		saved, err = c.getConfigProfile(ctx, id)
		if err != nil || saved.UUID != id {
			return zero, drift
		}
	}
	ids := []string{}
	for _, in := range saved.Inbounds {
		if in.UUID == "" || slices.Contains(ids, in.UUID) {
			return zero, drift
		}
		if !g.willEnable(in.Tag) {
			continue
		}
		ids = append(ids, in.UUID)
	}
	if len(ids) == 0 {
		return zero, drift
	}
	if g.starter != nil {
		if saved.UUID == g.starter.Profile || !g.canReplace(saved.Config) || !reflect.DeepEqual(cloneMap(config), cloneMap(saved.Config)) || len(ids) != len(sliceAny(config["inbounds"])) {
			return zero, drift
		}
	} else {
		for _, active := range before.ConfigProfile.ActiveInbounds {
			if findInboundUUID(saved.Inbounds, active.Tag) != active.UUID {
				return zero, drift
			}
		}
	}
	// inboundIDs returns sorted UUIDs. A new transit profile can already have
	// multiple inbounds when replacing the wizard's starter.
	slices.Sort(ids)
	if g.starter != nil {
		if _, err = g.starter.verify(ctx, c, before, g.meta); err != nil {
			return zero, err
		}
	}
	current, err := c.getNode(ctx, before.UUID)
	if err != nil || !sameBinding(current, before) {
		return zero, drift
	}
	if g.starter != nil && !g.starter.Transit && !g.starter.CDN {
		if err = g.beforeBind(); err != nil {
			return zero, err
		}
	}
	patchErr := c.patchNodeProfile(ctx, before.UUID, saved.UUID, ids)
	after, err := c.getNode(ctx, before.UUID)
	if err != nil || after.UUID != before.UUID {
		return zero, errors.Join(drift, patchErr)
	}
	if after.ConfigProfile.ActiveConfigProfileUUID == saved.UUID && slices.Equal(inboundIDs(after), ids) {
		g.node = after
		g.starter = nil
		g.beforeBind = nil
		g.live = saved
		if g.live.Name == "" {
			g.live.Name = name
		}
		if g.live.Config == nil {
			g.live.Config = cloneMap(config)
		}
		if c.journal != nil && g.pending {
			if err = c.journal.confirm(ctx, g.meta.ID, g); err != nil {
				return zero, fmt.Errorf("не удалось сохранить подтверждение привязки %s: %w", g.meta.Name, err)
			}
		}
		return g.live, nil
	}
	if old.UUID != "" && sameBinding(after, before) {
		p, e := c.getConfigProfile(ctx, old.UUID)
		if e == nil && p.UUID == old.UUID && p.Name == old.Name && reflect.DeepEqual(p.Config, cloneMap(config)) {
			if _, e = c.patchConfigProfile(ctx, old.UUID, old.Config); e != nil {
				return zero, errors.Join(drift, patchErr, e)
			}
			restored, readErr := c.getConfigProfile(ctx, old.UUID)
			if readErr != nil || restored.UUID != old.UUID || !reflect.DeepEqual(restored.Config, old.Config) {
				return zero, errors.Join(drift, patchErr, readErr)
			}
			return zero, errors.Join(errors.New("привязка не выполнена, восстановлен предыдущий профиль"), patchErr)
		}
	}
	return zero, errors.Join(drift, patchErr)
}
