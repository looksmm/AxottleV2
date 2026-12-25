package flowtools

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
)

type liveClientTemplate struct {
	id, name string
	before   map[string]any
}

func (c *remnawaveClient) clientTemplate(ctx context.Context, name string) (liveClientTemplate, error) {
	t := liveClientTemplate{name: name}
	var catalog struct {
		Total     *int
		Templates []struct {
			UUID, Name, TemplateType string
		}
	}
	if err := c.call(ctx, http.MethodGet, "/subscription-templates", nil, &catalog); err != nil {
		return t, err
	}
	if catalog.Templates == nil || catalog.Total != nil && *catalog.Total != len(catalog.Templates) {
		return t, fmt.Errorf("Remnawave вернул неполный список шаблонов")
	}
	for _, item := range catalog.Templates {
		if item.TemplateType != "XRAY_JSON" || item.Name != name {
			continue
		}
		if t.id != "" || item.UUID == "" {
			return t, fmt.Errorf("не удалось однозначно определить шаблон %s", name)
		}
		t.id = item.UUID
	}
	if t.id == "" {
		return t, nil
	}
	doc, err := c.readClientTemplate(ctx, t)
	t.before = doc
	return t, err
}

func (c *remnawaveClient) readClientTemplate(ctx context.Context, t liveClientTemplate) (map[string]any, error) {
	var v struct {
		UUID, Name, TemplateType string
		TemplateJSON             map[string]any
	}
	if err := c.call(ctx, http.MethodGet, "/subscription-templates/"+url.PathEscape(t.id), nil, &v); err != nil {
		return nil, err
	}
	if v.UUID != t.id || v.TemplateType != "XRAY_JSON" || v.Name != t.name || v.TemplateJSON == nil {
		return nil, fmt.Errorf("не удалось подтвердить содержимое шаблона %s", t.name)
	}
	return v.TemplateJSON, nil
}

func (c *remnawaveClient) upsertTemplate(ctx context.Context, t liveClientTemplate, doc map[string]any) (string, error) {
	if t.id == "" {
		var created struct{ UUID string }
		if err := c.call(ctx, http.MethodPost, "/subscription-templates", map[string]any{"name": t.name, "templateType": "XRAY_JSON"}, &created); err != nil {
			return "", err
		}
		t.id = created.UUID
		if t.id == "" {
			return "", fmt.Errorf("Remnawave не вернул UUID шаблона %s", t.name)
		}
	} else {
		// Hidden Hosts may take several calls. Do not overwrite a concurrent edit.
		current, err := c.readClientTemplate(ctx, t)
		if err != nil {
			return "", err
		}
		if !reflect.DeepEqual(current, t.before) {
			return "", fmt.Errorf("шаблон %s изменился во время Apply", t.name)
		}
	}
	if err := c.call(ctx, http.MethodPatch, "/subscription-templates", map[string]any{"uuid": t.id, "templateJson": doc}, nil); err != nil {
		return "", err
	}
	return t.id, nil
}

func checkCustomDestinations(doc map[string]any, rules []any, inject bool) error {
	if len(rules) == 0 {
		return nil
	}
	tags := func(v any) map[string]bool {
		result := map[string]bool{}
		for _, raw := range sliceAny(v) {
			entry, _ := raw.(map[string]any)
			if tag, ok := entry["tag"].(string); ok && tag != "" {
				result[tag] = true
			}
		}
		return result
	}
	outs := tags(doc["outbounds"])
	if !inject {
		outs["proxy"] = true
	} // Remnawave adds the server outbound.
	pools := tags(doc["routing"].(map[string]any)["balancers"])
	for _, raw := range rules {
		r := raw.(map[string]any)
		out, _ := r["outboundTag"].(string)
		pool, _ := r["balancerTag"].(string)
		if (out == "") == (pool == "") || out != "" && !outs[out] || pool != "" && !pools[pool] {
			return fmt.Errorf("не удалось сохранить назначение пользовательского правила маршрутизации")
		}
	}
	return nil
}
