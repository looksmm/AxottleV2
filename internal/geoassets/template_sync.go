package geoassets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// A template is eligible only through an active managed resource. Drafts,
// historical versions, matching names alone and foreign host bindings never
// grant permission to write a template.
type templateUpdate struct {
	panel                   remotePanel
	id, name, flow, binding string
	before, after           object
}
type templateSummary struct {
	Total   int  `json:"total"`
	Changed int  `json:"changed"`
	Current bool `json:"current"`
}

const templateSchema = `CREATE TABLE IF NOT EXISTS core_geo_template_sync (
 project_id text PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
 version bigint NOT NULL, total int NOT NULL, changed int NOT NULL)`

func templateLock(ctx context.Context, db *sql.DB, project string) (*sql.Tx, error) {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return nil, errStorage
	}
	var held, installed, busy bool
	if e = tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1, 84)),to_regclass('core_flow_apply_operations') IS NOT NULL`, project).Scan(&held, &installed); e == nil && held && installed {
		e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM core_flow_apply_operations WHERE project_id=$1 AND status IN ('started','applying','reconciliation_required'))`, project).Scan(&busy)
	}
	if e != nil || !held || busy {
		tx.Rollback()
		if e != nil {
			return nil, errStorage
		}
		return nil, errors.New("В проекте идёт изменение Flow. Завершите его и повторите сохранение.")
	}
	return tx, nil
}
func (r *Routing) templatePlan(ctx context.Context, tx *sql.Tx, s state, selected []string) ([]templateUpdate, error) {
	var installed bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass('connection_bundles') IS NOT NULL`).Scan(&installed); err != nil {
		return nil, errStorage
	}
	if !installed {
		return nil, nil
	}
	rows, e := tx.QueryContext(ctx, `SELECT b.id,coalesce(r.resource_id,''),coalesce(r.metadata_json->>'connection_id','')
 FROM connection_bundles b LEFT JOIN flow_generated_resources r ON r.bundle_id=b.id AND r.version_id=b.active_version_id
 AND r.resource_type='remnawave_host' AND r.ownership='managed_by_flow_builder' AND coalesce(r.metadata_json->>'role','standard')='standard'
 WHERE b.project_id=$1 AND b.ownership='managed_by_flow_builder' AND b.active_version_id IS NOT NULL ORDER BY 1,2`, s.Project)
	if e != nil {
		return nil, errStorage
	}
	defer rows.Close()
	connections := map[string]map[string]string{}
	found := map[string]bool{}
	for rows.Next() {
		var flow, host, connection string
		if e = rows.Scan(&flow, &host, &connection); e != nil {
			return nil, errStorage
		}
		if selected != nil && !slices.Contains(selected, flow) {
			continue
		}
		found[flow] = true
		if !resourceID.MatchString(host) || connection == "" || len(flow) < 8 {
			return nil, errors.New("Не удалось подтвердить привязку активного Flow к хосту.")
		}
		if connections[connection] == nil {
			connections[connection] = map[string]string{}
		}
		if prior := connections[connection][host]; prior != "" && prior != flow {
			return nil, errDrift
		}
		connections[connection][host] = flow
	}
	if rows.Err() != nil {
		return nil, errStorage
	}
	if selected != nil && len(found) != len(selected) {
		return nil, errors.New("У выбранных Flow нет полного набора активных привязок.")
	}
	var updates []templateUpdate
	for conn, owners := range connections {
		panel, err := r.remote(ctx, s.Project, conn)
		if err != nil {
			return nil, err
		}
		list, err := panel.planTemplates(ctx, owners, s.Policy)
		if err != nil {
			return nil, err
		}
		for i := range list {
			list[i].binding = digest([]string{conn, panel.base, list[i].binding})
		}
		updates = append(updates, list...)
	}
	return updates, nil
}

func (p remotePanel) planTemplates(ctx context.Context, owners map[string]string, policy Policy) ([]templateUpdate, error) {
	resp, err := p.request(ctx, "hosts", nil)
	if err != nil {
		return nil, err
	}
	hosts, ok := resp["hosts"].([]any)
	if !ok {
		return nil, errInvalidRules
	}
	seen := map[string]bool{}
	bindings := map[string][]string{}
	for _, v := range hosts {
		host, _ := v.(object)
		id := str(host, "uuid")
		if id == "" || seen[id] {
			return nil, errInvalidRules
		}
		seen[id] = true
		tpl := str(host, "xrayJsonTemplateUuid")
		if tpl == "" {
			if owners[id] != "" {
				return nil, errors.New("У активного хоста отсутствует привязка Xray JSON.")
			}
			continue
		}
		bindings[tpl] = append(bindings[tpl], id)
	}
	for host := range owners {
		if !seen[host] {
			return nil, errDrift
		}
	}
	var plan []templateUpdate
	for id, ids := range bindings {
		var flow string
		for _, host := range ids {
			if owners[host] != "" {
				flow = owners[host]
				break
			}
		}
		if flow == "" {
			continue
		}
		for _, host := range ids {
			if owners[host] != flow {
				return nil, errors.New("Шаблон используется посторонним хостом. Автоматическое обновление отменено.")
			}
		}
		if !resourceID.MatchString(id) || len(flow) < 8 {
			return nil, errDrift
		}
		slices.Sort(ids)
		item := templateUpdate{id: id, panel: p, flow: flow, binding: digest(ids)}
		tpl, e := p.request(ctx, tplPath+"/"+id, nil)
		if e != nil {
			return nil, e
		}
		prefix := strings.ToUpper(flow[:8])
		item.name = str(tpl, "name")
		inject := item.name == "AXO-"+prefix+"-inject"
		if !inject && item.name != "AXO-"+prefix+"-server" {
			return nil, errDrift
		}
		item.before, e = item.document(tpl)
		if e != nil || !validTemplate(item.before, inject, prefix) {
			return nil, fmt.Errorf("%s · структура шаблона изменилась, запись отменена", item.name)
		}
		item.after = cloneTemplate(item.before)
		policy.ConfigureXray(item.after, inject)
		if policy.Inline() {
			if err := CheckClientSelectors(item.after); err != nil {
				return nil, fmt.Errorf("%s · %w", item.name, err)
			}
		}
		plan = append(plan, item)
	}
	slices.SortFunc(plan, func(a, b templateUpdate) int { return strings.Compare(a.name, b.name) })
	return plan, nil
}

func cloneTemplate(src object) object {
	dst := object{}
	for k, v := range src {
		switch child := v.(type) {
		case object:
			dst[k] = cloneTemplate(child)
		case []any:
			dst[k] = slices.Clone(child)
		default:
			dst[k] = v
		}
	}
	return dst
}

func validTemplate(doc object, inject bool, prefix string) bool {
	dns, _ := doc["dns"].(object)
	rt, _ := doc["routing"].(object)
	rules, _ := rt["rules"].([]any)
	outs, _ := doc["outbounds"].([]any)
	if dns == nil || len(rules) == 0 || len(outs) == 0 {
		return false
	}
	tags := map[string]string{}
	for _, v := range outs {
		out, _ := v.(object)
		key := str(out, "tag")
		if key == "" || tags[key] != "" {
			return false
		}
		tags[key] = str(out, "protocol")
	}
	if tags["direct"] != "freedom" {
		return false
	}
	for _, v := range rules {
		if r, ok := v.(object); !ok || r["type"] != "field" {
			return false
		}
	}
	last := rules[len(rules)-1].(object)
	if last["network"] != "tcp,udp" || !(len(last) == 3 || last["ruleTag"] == "AXO-GEO-DEFAULT") {
		return false
	}
	if !inject {
		return last["outboundTag"] == "proxy" && tags["block"] == "blackhole"
	}
	rw, _ := doc["remnawave"].(object)
	groups, _ := rw["injectHosts"].([]any)
	if len(groups) == 0 || tags["axo-block"] != "blackhole" || tags["axo-dns-out"] != "dns" || last["balancerTag"] != "axo-primary" {
		return false
	}
	for _, v := range groups {
		group, _ := v.(object)
		if !strings.HasPrefix(str(group, "tagPrefix"), "AXO_"+prefix+"_") {
			return false
		}
	}
	balancers, _ := rt["balancers"].([]any)
	return slices.ContainsFunc(balancers, func(v any) bool { b, _ := v.(object); return b["tag"] == "axo-primary" })
}

func (u templateUpdate) document(t object) (object, error) {
	doc, _ := t["templateJson"].(object)
	if t["uuid"] != u.id || t["name"] != u.name || t["templateType"] != "XRAY_JSON" || doc == nil {
		return nil, errDrift
	}
	return doc, nil
}
func (u templateUpdate) read(ctx context.Context) (string, error) {
	t, err := u.panel.request(ctx, tplPath+"/"+u.id, nil)
	if err != nil {
		return "", err
	}
	doc, err := u.document(t)
	return digest(doc), err
}
func (u templateUpdate) write(ctx context.Context, from, to object) error {
	current, err := u.read(ctx)
	if err != nil {
		return err
	}
	if current == digest(to) {
		return nil
	}
	if current != digest(from) {
		return errDrift
	}
	_, patchErr := u.panel.request(ctx, tplPath, object{"uuid": u.id, "templateJson": to})
	check, e := u.read(ctx)
	if e == nil && check == digest(to) {
		return nil
	}
	return errors.Join(errUnknown, patchErr, e)
}
func applyTemplates(ctx context.Context, plan []templateUpdate) error {
	var done []templateUpdate
	for _, u := range plan {
		if digest(u.before) == digest(u.after) {
			continue
		}
		if err := u.write(ctx, u.before, u.after); err != nil {
			// Restore only if the remote still has our candidate, including the
			// template whose response may have been lost. Never overwrite drift.
			back, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
			defer cancel()
			done = append(done, u)
			for i := len(done) - 1; i >= 0; i-- {
				x := done[i]
				if e := x.write(back, x.after, x.before); e != nil {
					err = errors.Join(err, fmt.Errorf("проверьте %s вручную", x.name))
				}
			}
			return fmt.Errorf("%s · %w", u.name, err)
		}
		done = append(done, u)
	}
	return nil
}
