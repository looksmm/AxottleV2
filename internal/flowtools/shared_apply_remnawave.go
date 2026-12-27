package flowtools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

type remnawaveClient struct {
	delivery     *hostDelivery
	transport    flowconfig.XHTTP
	inboundXHTTP map[string]flowconfig.XHTTP
	extras       map[string]map[string]any
	first        map[string]firstEntry
	journal      *profileJournal
	bindings     map[string]*profileGuard
	base         string
	token        string
	http         *http.Client
}

type remnaInboundRef struct {
	UUID string `json:"uuid"`
	Tag  string `json:"tag"`
}

type remnaConfigProfile struct {
	UUID     string            `json:"uuid"`
	Name     string            `json:"name"`
	Config   map[string]any    `json:"config"`
	Inbounds []remnaInboundRef `json:"inbounds"`
}

type remnaNode struct {
	UUID          string `json:"uuid"`
	ConfigProfile struct {
		ActiveConfigProfileUUID string            `json:"activeConfigProfileUuid"`
		ActiveInbounds          []remnaInboundRef `json:"activeInbounds"`
	} `json:"configProfile"`
}

func (c *remnawaveClient) call(ctx context.Context, method, path string, payload, out any) error {
	base := strings.TrimSuffix(strings.TrimRight(c.base, "/"), "/api")
	fullURL := base + "/api" + path
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("User-Agent", "Axottle/2.0")
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode == http.StatusNotFound && method == http.MethodGet && strings.HasPrefix(path, "/users/by-username/") {
			var problem struct{ ErrorCode string }
			if json.Unmarshal(rawResp, &problem) == nil && problem.ErrorCode == "A063" {
				return errNoTransitUser
			}
		}
		msg := strings.TrimSpace(string(rawResp))
		if len(msg) > 240 {
			msg = msg[:240]
		}
		return fmt.Errorf("HTTP %d %s %s: %s", resp.StatusCode, method, path, msg)
	}
	if out == nil {
		return nil
	}
	var env struct {
		Response json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(rawResp, &env); err != nil {
		return err
	}
	if len(env.Response) > 0 {
		return json.Unmarshal(env.Response, out)
	}
	return json.Unmarshal(rawResp, out)
}

func (c *remnawaveClient) getNode(ctx context.Context, uuid string) (remnaNode, error) {
	var n remnaNode
	err := c.call(ctx, http.MethodGet, "/nodes/"+url.PathEscape(uuid), nil, &n)
	return n, err
}

func (c *remnawaveClient) getConfigProfile(ctx context.Context, uuid string) (remnaConfigProfile, error) {
	var p remnaConfigProfile
	err := c.call(ctx, http.MethodGet, "/config-profiles/"+url.PathEscape(uuid), nil, &p)
	return p, err
}

func (c *remnawaveClient) createConfigProfile(ctx context.Context, name string, config map[string]any) (remnaConfigProfile, error) {
	var p remnaConfigProfile
	err := c.call(ctx, http.MethodPost, "/config-profiles", map[string]any{"name": name, "config": config}, &p)
	return p, err
}

func (c *remnawaveClient) patchConfigProfile(ctx context.Context, uuid string, config map[string]any) (remnaConfigProfile, error) {
	var p remnaConfigProfile
	err := c.call(ctx, http.MethodPatch, "/config-profiles", map[string]any{"uuid": uuid, "config": config}, &p)
	return p, err
}

func (c *remnawaveClient) patchNodeProfile(ctx context.Context, nodeUUID, profileUUID string, activeInbounds []string) error {
	return c.call(ctx, http.MethodPatch, "/nodes", map[string]any{
		"uuid": nodeUUID,
		"configProfile": map[string]any{
			"activeConfigProfileUuid": profileUUID,
			"activeInbounds":          activeInbounds,
		},
	}, nil)
}

type remnaSquadRef struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
}

func (c *remnawaveClient) listSquadRefs(ctx context.Context) ([]remnaSquadRef, error) {
	var res struct {
		InternalSquads []remnaSquadRef `json:"internalSquads"`
	}
	if err := c.call(ctx, http.MethodGet, "/internal-squads", nil, &res); err != nil {
		return nil, err
	}
	out := make([]remnaSquadRef, 0, len(res.InternalSquads))
	for _, s := range res.InternalSquads {
		if s.UUID != "" {
			out = append(out, s)
		}
	}
	return out, nil
}

func (c *remnawaveClient) addInboundToSquad(ctx context.Context, squadUUID, inboundUUID string) error {
	return c.addInboundsToSquad(ctx, squadUUID, []string{inboundUUID})
}

func (c *remnawaveClient) addInboundsToSquad(ctx context.Context, squadUUID string, addIDs []string) error {
	if squadUUID == "" || len(addIDs) == 0 {
		return nil
	}
	var sq struct {
		UUID     string            `json:"uuid"`
		Inbounds []remnaInboundRef `json:"inbounds"`
	}
	if err := c.call(ctx, http.MethodGet, "/internal-squads/"+url.PathEscape(squadUUID), nil, &sq); err != nil {
		return err
	}
	ids := make([]string, 0, len(sq.Inbounds)+len(addIDs))
	for _, in := range sq.Inbounds {
		if in.UUID != "" && !slices.Contains(ids, in.UUID) {
			ids = append(ids, in.UUID)
		}
	}
	changed := false
	for _, aid := range addIDs {
		if aid != "" && !slices.Contains(ids, aid) {
			ids = append(ids, aid)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return c.call(ctx, http.MethodPatch, "/internal-squads", map[string]any{"uuid": squadUUID, "inbounds": ids}, nil)
}

type hostUpsertParams struct {
	CDN                  bool
	XHTTPTLS             bool
	Hysteria             bool
	Remark               string
	Address              string
	Port                 int
	SNI                  string
	Network              string
	Path                 string
	WSHost               string
	Fingerprint          string
	ServerDescription    string
	ProfileUUID          string
	InboundUUID          string
	VlessRouteID         int
	IncludeSquadID       string
	IsHidden             bool
	XrayJSONTemplateUUID string
}

func (c *remnawaveClient) upsertHost(ctx context.Context, existingHostUUID string, p hostUpsertParams) (string, error) {
	if existingHostUUID == "" {
		hosts, err := c.listHosts(ctx)
		if err != nil {
			return "", err
		}
		for _, h := range hosts {
			if h.IsHidden != p.IsHidden {
				continue
			}
			if p.IsHidden {
				if h.Remark != p.Remark {
					continue
				}
			} else {
				if h.Inbound.InboundUUID != p.InboundUUID || h.TemplateUUID != p.XrayJSONTemplateUUID {
					continue
				}
				if p.VlessRouteID > 0 {
					if h.VlessRouteID == nil || *h.VlessRouteID != p.VlessRouteID {
						continue
					}
				} else if h.VlessRouteID != nil || h.Remark != p.Remark {
					continue
				}
			}
			existingHostUUID = h.UUID
			break
		}
	}
	return c.writeHost(ctx, existingHostUUID, p)
}

func (c *remnawaveClient) patchHost(ctx context.Context, id string, payload map[string]any) error {
	payload["uuid"] = id
	var result struct {
		UUID string `json:"uuid"`
	}
	if err := c.call(ctx, http.MethodPatch, "/hosts", payload, &result); err != nil {
		return err
	}
	if result.UUID != id {
		return errors.New("Remnawave did not confirm the requested host UUID")
	}
	return nil
}

func (c *remnawaveClient) writeHost(ctx context.Context, existingHostUUID string, p hostUpsertParams) (string, error) {
	payload := map[string]any{
		"remark":        p.Remark,
		"address":       p.Address,
		"port":          p.Port,
		"sni":           p.SNI,
		"fingerprint":   p.Fingerprint,
		"securityLayer": "DEFAULT",
		"isDisabled":    false,
		"isHidden":      p.IsHidden,
		"inbound": map[string]any{
			"configProfileUuid":        p.ProfileUUID,
			"configProfileInboundUuid": p.InboundUUID,
		},
	}
	if p.XHTTPTLS {
		if p.CDN || p.WSHost != "" || p.Hysteria || !validTLSPort(p.Port) || p.SNI == "" || !flowconfig.DirectXHTTP(p.Address, p.Address, p.SNI, p.Path, "auto") {
			return "", errors.New("Параметры выдачи XHTTP + TLS не совпадают с проверенным входом.")
		}
		payload["host"], payload["alpn"] = p.Address, "h2"
		// Reset any previous host override. Verify the name from SNI, including
		// clients that only support ordinary TLS certificate verification.
		payload["verifyPeerCertByName"] = nil
		payload["overrideSniFromAddress"], payload["keepSniBlank"] = false, false
	}
	if p.CDN {
		if err := cdnHost(payload, p); err != nil {
			return "", err
		}
	} else if p.WSHost != "" {
		ws, e := (flowconfig.WebSocket{Host: p.WSHost, Path: p.Path}).Resolve(p.Address, p.SNI)
		if e != nil {
			return "", e
		}
		payload["host"], payload["path"], payload["sni"] = ws.Host, ws.Path, ws.Host
		payload["alpn"] = "http/1.1"
		payload["xhttpExtraParams"] = nil
		payload["overrideSniFromAddress"] = false
		payload["keepSniBlank"] = false
	} else if p.Hysteria {
		payload["path"] = nil
		payload["host"] = nil
		payload["fingerprint"] = nil
		payload["alpn"] = "h3"
		p.VlessRouteID = 0
	} else if p.Network == "xhttp" || p.Network == "splithttp" || p.XHTTPTLS {
		payload["path"] = firstNonEmpty(p.Path, "/")
		x, override := c.inboundXHTTP[p.InboundUUID]
		if !override {
			x = c.transport
		}
		if x.Managed {
			// A saved copy of the old Flow Studio preset can arrive from
			// either UI. Only migrate the stock pair on client Hosts.
			if x.KeepAlive == oldKeepAlive && x.Lifetime == oldLifetime {
				x.KeepAlive, x.Lifetime = mobileKeepAlive, mobileLifetime
			}
			payload["xhttpExtraParams"] = x.Extra(c.extras[existingHostUUID])
		}
	} else if p.Network == "httpupgrade" {
		payload["path"] = firstNonEmpty(p.Path, "/")
	}
	if c.delivery != nil {
		c.delivery.setTransport(existingHostUUID, p, payload)
	}
	if p.VlessRouteID > 0 {
		payload["vlessRouteId"] = p.VlessRouteID
	} else {
		payload["vlessRouteId"] = nil
	}
	if p.XrayJSONTemplateUUID != "" {
		payload["xrayJsonTemplateUuid"] = p.XrayJSONTemplateUUID
	} else if !p.IsHidden {
		payload["xrayJsonTemplateUuid"] = nil
	}
	if p.ServerDescription != "" {
		payload["serverDescription"] = p.ServerDescription
	}
	if p.IncludeSquadID != "" {
		payload["internalSquads"] = map[string]any{"mode": "ALLOW_ONLY", "squads": []string{p.IncludeSquadID}}
	}
	if existingHostUUID != "" {
		// A failed update might already have reached Remnawave. Never
		// follow it with a POST that could publish a second host.
		if err := c.patchHost(ctx, existingHostUUID, payload); err != nil {
			return "", err
		}
		return c.trackDelivery(existingHostUUID, p, payload)
	}
	var created struct {
		UUID string `json:"uuid"`
	}
	if err := c.call(ctx, http.MethodPost, "/hosts", payload, &created); err != nil {
		return "", err
	}
	if created.UUID == "" {
		return "", errors.New("Remnawave did not return a host UUID")
	}
	return c.trackDelivery(created.UUID, p, payload)
}

func findInboundUUID(inbounds []remnaInboundRef, tag string) string {
	for _, in := range inbounds {
		if in.Tag == tag {
			return in.UUID
		}
	}
	return ""
}
