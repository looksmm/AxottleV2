package geoassets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"
)

const tplPath = "subscription-templates"
const pagePath = "subscription-page-configs"

func str(o object, k string) string { s, _ := o[k].(string); return s }
func clientCatalog(ctx context.Context, p remotePanel, out object) error {
	for _, item := range []struct{ path, key string }{{tplPath, "templates"}, {pagePath, "configs"}} {
		resp, e := p.request(ctx, item.path, nil)
		if e != nil {
			out[item.key+"_error"] = e.Error()
			continue
		}
		items, _ := resp[item.key].([]any)
		list := []object{}
		for _, raw := range items {
			v, _ := raw.(object)
			if resourceID.MatchString(str(v, "uuid")) {
				list = append(list, object{"id": v["uuid"], "name": v["name"], "type": v["templateType"]})
			}
		}
		out[item.key] = list
	}
	return nil
}

type copyPlan struct {
	format clientFormat
	body   object
}
type publishPlan struct {
	p        remotePanel
	settings *ruleset
	original string
	page     object
	oldPage  string
	copies   []copyPlan
	Revision string
	Steps    []string
	Buttons  int
}

func (b *publication) plan(ctx context.Context, p remotePanel) (*publishPlan, error) {
	plan := &publishPlan{p: p}
	settings, err := p.read(ctx)
	if err != nil {
		return nil, err
	}
	b.Backend = digest([]string{p.base, settings.id})
	plan.original = settings.revision()
	refs := []any{b.Backend, plan.original}
	if b.Options.Detect {
		plan.settings = settings
		for _, f := range formats {
			if !b.Options.has(f.Key) {
				continue
			}
			if f.native() {
				id := b.Options.Sources[f.Key]
				if !resourceID.MatchString(id) {
					return nil, fmt.Errorf("Выберите исходный шаблон %s.", f.Label)
				}
				src, err := p.request(ctx, tplPath+"/"+id, nil)
				if err != nil {
					return nil, err
				}
				if src["uuid"] != id || src["templateType"] != f.Type {
					return nil, errTemplate
				}
				refs = append(refs, src)
				body, e := templateBody(f, src, b.link())
				if e != nil {
					return nil, fmt.Errorf("%s · %w", f.Label, e)
				}
				plan.copies = append(plan.copies, copyPlan{f, body})
			}
			if (f.Key == "happ" || f.Key == "incy" && b.Options.Inline) && len(b.happ()) > 7500 {
				return nil, errors.New("Слишком большой заголовок routing. Сократите Direct или используйте ручную установку.")
			}
			rule := f.rule(b, b.happ())
			b.Rules[f.Key] = digest(rule)
			insertClientRule(settings, f, rule)
		}
		for _, f := range formats {
			if b.Options.has(f.Key) {
				idx := settings.find(str(f.rule(b, ""), "name"))
				if idx < 0 {
					return nil, errChanged
				}
				plan.Steps = append(plan.Steps, fmt.Sprintf("%s · %s · позиция %d", f.Label, f.Type, idx+1))
			}
		}
	}
	if b.Options.Page != "" {
		cfg, e := p.page(ctx, b.Options.Page)
		if e != nil {
			return nil, e
		}
		plan.oldPage = digest(cfg)
		refs = append(refs, plan.oldPage)
		b.PageHash, plan.Buttons, e = pageBlocks(cfg, b.link(), "", false)
		if e != nil {
			return nil, e
		}
		plan.page = cfg
	}
	plan.Revision = digest(refs)
	return plan, nil
}
func (p remotePanel) page(ctx context.Context, id string) (object, error) {
	if !resourceID.MatchString(id) {
		return nil, errChanged
	}
	doc, e := p.request(ctx, pagePath+"/"+id, nil)
	if e != nil {
		return nil, e
	}
	cfg, _ := doc["config"].(object)
	if doc["uuid"] != id || cfg == nil {
		return nil, errors.New("Не удалось прочитать страницу подписки Remnawave.")
	}
	return cfg, nil
}
func (p remotePanel) writePage(ctx context.Context, id, old string, next object) error {
	current, e := p.page(ctx, id)
	if e != nil || digest(current) != old {
		return errChanged
	}
	_, writeErr := p.request(ctx, pagePath, object{"uuid": id, "config": next})
	actual, e := p.page(ctx, id)
	if e == nil && digest(actual) == digest(next) {
		return nil
	}
	if writeErr != nil {
		return writeErr
	}
	return errors.New("Remnawave не подтвердил изменение страницы подписки.")
}
func (p remotePanel) writeRules(ctx context.Context, old string, next *ruleset) error {
	check, e := p.read(ctx)
	if e != nil || check.revision() != old {
		return errChanged
	}
	_, writeErr := p.request(ctx, "subscription-settings", object{"uuid": next.id, "responseRules": next.config})
	actual, e := p.read(ctx)
	if e == nil && actual.revision() == next.revision() {
		return nil
	}
	if writeErr != nil {
		return writeErr
	}
	return errors.New("Изменения правил не подтверждены. Проверьте состояние Remnawave.")
}
func templateHash(v object) string { return digest([]any{v["templateJson"], v["encodedTemplateYaml"]}) }
func (b *publication) publish(ctx context.Context, db *sql.DB, project string, plan *publishPlan) error {
	p := plan.p
	for _, c := range plan.copies {
		f := c.format
		doc, e := p.send(ctx, "POST", tplPath, object{"name": b.templateName(f), "templateType": f.Type})
		if e != nil {
			return e
		}
		id := str(doc, "uuid")
		if !resourceID.MatchString(id) || doc["name"] != b.templateName(f) || doc["templateType"] != f.Type {
			return errTemplate
		}
		b.Copies[f.Key] = templateRef{ID: id, Hash: templateHash(doc), Intended: templateHash(c.body)}
		if e = b.store(ctx, db, project, nil, false); e != nil {
			return e
		}
		c.body["uuid"] = id
		_, writeErr := p.request(ctx, tplPath, c.body)
		actual, e := p.request(ctx, tplPath+"/"+id, nil)
		if e != nil || actual["name"] != b.templateName(f) || actual["templateType"] != f.Type || templateHash(actual) != templateHash(c.body) {
			if writeErr != nil {
				return writeErr
			}
			return errTemplate
		}
		b.Copies[f.Key] = templateRef{ID: id, Hash: templateHash(actual)}
		if e = b.store(ctx, db, project, nil, false); e != nil {
			return e
		}
	}
	if plan.page != nil {
		if e := p.writePage(ctx, b.Options.Page, plan.oldPage, plan.page); e != nil {
			return e
		}
	}
	if plan.settings != nil {
		return p.writeRules(ctx, plan.original, plan.settings)
	}
	return nil
}
func (b *publication) check(ctx context.Context, p remotePanel, removing bool) (*ruleset, error) {
	s, e := p.read(ctx)
	if e != nil {
		return nil, e
	}
	if digest([]string{p.base, s.id}) != b.Backend {
		return nil, errDrift
	}
	for _, f := range formats {
		if b.Rules[f.Key] == "" {
			continue
		}
		i := s.find(str(f.rule(b, ""), "name"))
		if i == -1 && removing {
			continue
		}
		if i < 0 {
			return nil, errDrift
		}
		actual := digest(s.rules[i])
		if actual != b.Rules[f.Key] && (f.Key != "happ" || actual != b.NextHapp) && (f.Key != "incy" || actual != b.NextIncy) {
			return nil, errDrift
		}
	}
	return s, nil
}
func (b *publication) rollback(ctx context.Context, db *sql.DB, project string, p remotePanel) error {
	if b.Options.remote() {
		s, e := b.check(ctx, p, true)
		if e != nil {
			return e
		}
		original := s.revision()
		for _, f := range formats {
			if b.Rules[f.Key] == "" {
				continue
			}
			idx := s.find(str(f.rule(b, ""), "name"))
			if idx >= 0 {
				s.rules = slices.Delete(s.rules, idx, idx+1)
			}
		}
		s.config["rules"] = s.rules
		var cfg object
		var old string
		if b.Options.Page != "" {
			cfg, e = p.page(ctx, b.Options.Page)
			if e != nil {
				return e
			}
			old = digest(cfg)
			if _, _, e = pageBlocks(cfg, b.link(), b.PageHash, true); e != nil {
				return e
			}
		}
		// The pending marker allows a partial rollback to be resumed.
		b.Pending = true
		if e = b.store(ctx, db, project, nil, false); e != nil {
			return e
		}
		if s.revision() != original {
			if e = p.writeRules(ctx, original, s); e != nil {
				return e
			}
		}
		if cfg != nil && old != digest(cfg) {
			if e = p.writePage(ctx, b.Options.Page, old, cfg); e != nil {
				return e
			}
		}
		if len(b.Copies) > 0 {
			catalog, e := p.request(ctx, tplPath, nil)
			if e != nil {
				return e
			}
			items, ok := catalog["templates"].([]any)
			if !ok {
				return errTemplate
			}
			for _, f := range formats {
				ref, ok := b.Copies[f.Key]
				if !ok {
					continue
				}
				exists := slices.ContainsFunc(items, func(x any) bool { v, _ := x.(object); return v["uuid"] == ref.ID })
				if !exists {
					continue
				}
				for _, raw := range s.rules {
					mods, _ := raw.(object)["responseModifications"].(object)
					if mods["subscriptionTemplate"] == b.templateName(f) {
						return errors.New("Копия шаблона используется другим правилом. Проверьте Remnawave.")
					}
				}
				doc, err := p.request(ctx, tplPath+"/"+ref.ID, nil)
				if err != nil || doc["name"] != b.templateName(f) || doc["templateType"] != f.Type || (templateHash(doc) != ref.Hash && templateHash(doc) != ref.Intended) {
					return errDrift
				}
				if _, err = p.send(ctx, "DELETE", tplPath+"/"+ref.ID, nil); err != nil {
					return err
				}
			}
		}
	}
	_, e := db.ExecContext(ctx, "DELETE FROM core_geo_clients WHERE project_id=$1 AND token=$2", project, b.Key)
	return e
}
func (b *publication) refresh(ctx context.Context, db *sql.DB, project string, p remotePanel, s state, files *providers, action string) error {
	if b.Pending {
		return errors.New("Завершите откат перед синхронизацией.")
	}
	next := *b
	if action == "daily" || action == "pin" {
		next.Options.Updates = action == "daily"
	}
	next.Version = s.Version
	next.Profile = s.Profile
	if files != nil || !b.sameRules(s) {
		next.Policy = s.Policy
		next.Tag = s.Release.Tag
	}
	if next.Policy.Inline() {
		next.Options.Updates = false
		next.HeaderUpdated = 0
	} else if next.Policy.Default && next.happ() != b.happ() {
		next.HeaderUpdated = max(b.HeaderUpdated+1, time.Now().Unix())
	}
	if b.Options.Detect {
		rules, err := b.check(ctx, p, false)
		if err != nil {
			return err
		}
		before := rules.revision()
		// Both applications consume the same payload. Update the two formats
		// in a single revision-checked replacement of responseRules.
		for _, f := range formats {
			refreshIncy := f.Key == "incy" && (b.Options.Inline || next.Policy.Inline())
			if !b.Options.has(f.Key) || (f.Key != "happ" && !refreshIncy) {
				continue
			}
			if len(next.happ()) > 7500 {
				return errors.New("Сократите профиль для передачи в заголовке.")
			}
			rule := f.rule(&next, next.happ())
			idx := rules.find(str(rule, "name"))
			if idx < 0 {
				return errDrift
			}
			if digest(rules.rules[idx]) != digest(rule) {
				if f.Key == "happ" {
					b.NextHapp = digest(rule)
				} else {
					b.NextIncy = digest(rule)
				}
				rules.rules[idx] = rule
			}
		}
		if before != rules.revision() {
			if err = b.store(ctx, db, project, nil, false); err != nil {
				return err
			}
			if err = p.writeRules(ctx, before, rules); err != nil {
				return err
			}
		}
		for _, f := range formats {
			if b.Rules[f.Key] == "" {
				continue
			}
			idx := rules.find(str(f.rule(b, ""), "name"))
			if idx < 0 {
				return errDrift
			}
			next.Rules[f.Key] = digest(rules.rules[idx])
		}
		next.NextHapp = ""
		next.NextIncy = ""
	}
	next.Updated = time.Now().UTC()
	next.Note = ""
	return next.store(ctx, db, project, files, false)
}
