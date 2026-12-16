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
	starter    *firstEntry
	meta       nodeMeta
	beforeBind func() error
	node       remnaNode
	live       remnaConfigProfile
}

func (c *remnawaveClient) inspectBindings(ctx context.Context, db *sql.DB, project, conn string, nodes map[string]nodeMeta, plans ...*compiledProfile) error {
	c.bindings = make(map[string]*profileGuard)
	for _, plan := range plans {
		if plan == nil {
			continue
		}
		for _, id := range plan.NodeIDs {
			n := nodes[id]
			if n.RemnawaveNodeID == "" {
				return fmt.Errorf("Нода %s не привязана к Remnawave", n.Name)
			}
			if c.bindings[id] != nil {
				continue
			}
			remote, err := c.getNode(ctx, n.RemnawaveNodeID)
			if err != nil || remote.UUID != n.RemnawaveNodeID || remote.ConfigProfile.ActiveInbounds == nil {
				return fmt.Errorf("Не удалось подтвердить действующие входы %s в Remnawave. Повторите проверку", n.Name)
			}
			var owned bool
			err = db.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM connection_bundles b JOIN flow_generated_resources r ON r.bundle_id=b.id AND b.active_version_id=r.version_id
 WHERE b.project_id=n.project_id AND r.ownership='managed_by_flow_builder' AND r.resource_type='remnawave_config_profile'
 AND r.metadata_json->>'node_id'=n.id AND coalesce(r.metadata_json->>'connection_id',n.connection_id)=n.connection_id
 AND r.resource_id=$5)
 FROM nodes n WHERE n.project_id=$1 AND n.connection_id=$2 AND n.id=$3 AND n.remnawave_node_id=$4
 AND n.status='active' AND n.management_mode IN ('managed','axottle_managed')`, project, conn, id, remote.UUID, remote.ConfigProfile.ActiveConfigProfileUUID).Scan(&owned)
			if err != nil {
				return fmt.Errorf("Проверьте привязку агента %s к проекту и подключению Remnawave", n.Name)
			}
			if x, ok := c.first[id]; ok {
				if owned || plan.Role != "entry" {
					return fmt.Errorf("%s · назначение ноды изменилось", n.Name)
				}
				actual, cid, e := wizardEntry(ctx, db, project, n)
				actual.Hash, actual.Site = x.Hash, x.Site
				if e != nil || cid != conn || x != actual || x.Hash == "" || x.Version == "" || x.Site.Revision == "" {
					return fmt.Errorf("%s · параметры установки изменились. Пересоберите план", n.Name)
				}
				if _, e = x.verify(ctx, c, remote, n); e != nil {
					return fmt.Errorf("%s · %w", n.Name, e)
				}
				c.bindings[id] = &profileGuard{node: remote, starter: &x, meta: n}
				continue
			}
			g, err := c.inspectProfile(ctx, n.Name, remote, owned)
			if err != nil {
				return err
			}
			c.bindings[id] = g
		}
	}
	return nil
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

// Refuse to overwrite a changed binding. Check the actual result even when
// the PATCH response was lost. Restore only our own unchanged profile write.
func (c *remnawaveClient) saveBoundProfile(ctx context.Context, g *profileGuard, name string, config map[string]any) (remnaConfigProfile, error) {
	var zero remnaConfigProfile
	drift := errors.New("назначение или активные входы изменились, нужна повторная сверка")
	if g == nil || (g.starter == nil && !g.preserves(config)) || (g.starter != nil && !g.canReplace(config)) {
		return zero, drift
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
		// Do not re-enable a manually disabled inbound.
		if prev := findInboundUUID(old.Inbounds, in.Tag); prev != "" && !slices.Contains(inboundIDs(before), prev) {
			continue
		}
		ids = append(ids, in.UUID)
	}
	if len(ids) == 0 {
		return zero, drift
	}
	if g.starter != nil {
		if saved.UUID == g.starter.Profile || len(ids) != 1 || !g.canReplace(saved.Config) || saved.Inbounds[0].Tag != stringVal(cloneMap(sliceAny(config["inbounds"])[0])["tag"]) {
			return zero, drift
		}
	} else {
		for _, active := range before.ConfigProfile.ActiveInbounds {
			if findInboundUUID(saved.Inbounds, active.Tag) != active.UUID {
				return zero, drift
			}
		}
		slices.Sort(ids)
	}
	if g.starter != nil {
		if _, err = g.starter.verify(ctx, c, before, g.meta); err != nil {
			return zero, err
		}
	}
	current, err := c.getNode(ctx, before.UUID)
	if err != nil || !sameBinding(current, before) {
		return zero, drift
	}
	if g.starter != nil {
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
