package flowtools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2/internal/flowconfig"
)

// Public authority, CDN hostname and the receiving node are independent.
// Only the reviewed graph (never a client-provided probe URL) defines them.
type wsOrigin struct {
	Host         string `json:"host"`
	Node         string `json:"node_id"`
	Block        string `json:"block_id"`
	RequireCNAME bool   `json:"require_cname,omitempty"`
}
type wsDelivery struct {
	Selection string     `json:"selection"`
	Primary   int        `json:"primary"`
	Filtered  int        `json:"filtered"`
	Origins   []wsOrigin `json:"origins,omitempty"`
}

func webDeliveryFor(rows []map[string]any, pools *webPoolPlan) *wsDelivery {
	if len(rows) == 0 {
		return nil
	}
	d := &wsDelivery{Selection: "server", Primary: len(rows)}
	if pools != nil {
		d.Selection = "client"
		d.Primary = len(pools.Main)
		d.Filtered = len(pools.Filtered)
	}
	for _, row := range rows {
		if host := stringVal(row["cdn_host"]); host != "" {
			d.Origins = append(d.Origins, wsOrigin{host, stringVal(row["node_id"]), stringVal(row["front_id"]), pools != nil})
		}
	}
	return d
}

type cfRecord struct {
	Name, Type, Content string
	Proxied             bool
}

func acceptsOrigin(c wsOrigin, n nodeMeta, rows []cfRecord) bool {
	if n.ID == "" || c.Node != n.ID || !flowconfig.WebDomain(c.Host) {
		return false
	}
	count := 0
	cname := false
	for _, r := range rows {
		if !strings.EqualFold(r.Name, c.Host) {
			return false
		}
		switch r.Type {
		case "A":
			if c.RequireCNAME || r.Content == "" || r.Content != n.IP {
				return false
			}
		case "AAAA":
			a := cascadeIPv6(r.Content)
			if c.RequireCNAME || !n.hasIPv6(a) {
				return false
			}
		case "CNAME":
			if !flowconfig.WebDomain(n.Domain) || strings.EqualFold(n.Domain, c.Host) || !strings.EqualFold(strings.TrimSuffix(r.Content, "."), n.Domain) {
				return false
			}
			cname = true
		default:
			continue
		}
		if !r.Proxied {
			return false
		}
		count++
	}
	return count > 0 && (!cname || count == 1)
}

type cfReadZone struct{ id, token string }

var cfZoneID = regexp.MustCompile("^[0-9a-f]{32}$")
var errZoneRead = errors.New("Не удалось прочитать подключённую зону Cloudflare этого проекта.")

func (s *LocalReality) wsZone(ctx context.Context, project, host string) (cfReadZone, error) {
	if s.Database == nil || s.Secrets == nil || project == "" || !flowconfig.WebDomain(host) {
		return cfReadZone{}, errZoneRead
	}
	rows, err := s.Database.QueryContext(ctx, `SELECT i.zone_id,i.credential_secret_id,lower(i.root_domain) FROM integrations i
 JOIN secrets s ON s.id=i.credential_secret_id AND s.kind='cloudflare_api_token'
 WHERE i.project_id=$1 AND i.type='cloudflare' AND i.status='verified'
 AND (lower(i.root_domain)=$2 OR right($2,length(i.root_domain)+1)='.'||lower(i.root_domain))
 ORDER BY length(i.root_domain) DESC LIMIT 2`, project, host)
	if err != nil {
		return cfReadZone{}, errZoneRead
	}
	defer rows.Close()
	var zone, ref, root string
	if !rows.Next() || rows.Scan(&zone, &ref, &root) != nil || !cfZoneID.MatchString(zone) || !flowconfig.WebDomain(root) {
		return cfReadZone{}, errZoneRead
	}
	if rows.Next() {
		var a, b, alt string
		if rows.Scan(&a, &b, &alt) != nil || alt == root {
			return cfReadZone{}, errZoneRead
		}
	}
	if rows.Close() != nil || rows.Err() != nil {
		return cfReadZone{}, errZoneRead
	}
	key, _, err := s.Secrets.Get(ctx, ref)
	if err != nil || len(key) == 0 {
		return cfReadZone{}, errZoneRead
	}
	return cfReadZone{zone, strings.TrimSpace(string(key))}, nil
}

type cfZoneGet func(context.Context, cfReadZone, string, any) error

func readCF(ctx context.Context, z cfReadZone, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.cloudflare.com/client/v4/zones/"+z.id+path, nil)
	if err != nil {
		return errZoneRead
	}
	req.Header.Set("Authorization", "Bearer "+z.token)
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return errZoneRead
	}
	defer res.Body.Close()
	var reply struct {
		Success bool
		Result  json.RawMessage
		Info    struct {
			Pages int `json:"total_pages"`
		} `json:"result_info"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&reply) != nil || !reply.Success || reply.Info.Pages > 1 || json.Unmarshal(reply.Result, out) != nil {
		return errZoneRead
	}
	return nil
}

type wsObservation struct {
	Node   string `json:"node_id"`
	Block  string `json:"block_id"`
	Host   string `json:"host"`
	DNS    string `json:"dns"`
	TLS    string `json:"tls"`
	Actual string `json:"actual,omitempty"`
}

func (s *LocalReality) inspectOrigins(ctx context.Context, project string, d *wsDelivery, nodes map[string]nodeMeta) []wsObservation {
	if d == nil || len(d.Origins) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	return inspectOrigins(ctx, project, d.Origins, nodes, s.wsZone, readCF)
}
func inspectOrigins(ctx context.Context, project string, origins []wsOrigin, nodes map[string]nodeMeta, zone func(context.Context, string, string) (cfReadZone, error), get cfZoneGet) []wsObservation {
	var list []wsObservation
	modes := map[string]string{}
	for _, o := range origins {
		obs := wsObservation{Node: o.Node, Block: o.Block, Host: o.Host, DNS: "unknown", TLS: "unknown"}
		z, err := zone(ctx, project, o.Host)
		if err == nil {
			var records []cfRecord
			if get(ctx, z, "/dns_records?name="+url.QueryEscape(o.Host)+"&per_page=100", &records) == nil {
				obs.DNS = "mismatch"
				if acceptsOrigin(o, nodes[o.Node], records) {
					obs.DNS = "match"
				} else {
					// Show only names already visible in this project. DNS answers,
					// credentials and addresses of third parties never enter the plan.
					for _, candidate := range nodes {
						target := o
						target.Node = candidate.ID
						if acceptsOrigin(target, candidate, records) {
							if obs.Actual != "" {
								obs.Actual = ""
								break
							}
							obs.Actual = candidate.Name
						}
					}
				}
			}
			if _, exists := modes[z.id]; !exists {
				modes[z.id] = "unknown"
				var setting struct{ ID, Value string }
				if get(ctx, z, "/settings/ssl", &setting) == nil && setting.ID == "ssl" {
					switch setting.Value {
					case "strict", "origin_pull":
						modes[z.id] = "strict"
					case "off", "flexible", "full":
						modes[z.id] = "insufficient"
					}
				}
			}
			obs.TLS = modes[z.id]
		}
		list = append(list, obs)
	}
	return list
}
func (o wsObservation) problems(n nodeMeta) []string {
	var msgs []string
	switch o.DNS {
	case "match":
	case "mismatch":
		msgs = append(msgs, fmt.Sprintf("Cloudflare · %s. Проверьте проксирование и назначение DNS. Ожидается %s (%s). Смена ноды в Flow не меняет DNS.", o.Host, n.Name, n.Domain))
	default:
		msgs = append(msgs, "Не удалось проверить DNS для "+o.Host+". Проверьте подключение зоны в этом проекте и доступ DNS Read.")
	}
	switch o.TLS {
	case "strict":
	case "insufficient":
		msgs = append(msgs, "Cloudflare не подтвердил строгую проверку сертификата сервера. Проверьте фактический режим зоны.")
	default:
		msgs = append(msgs, "Не удалось прочитать режим TLS зоны. Проверьте доступ Zone Settings Read. Для публикации нужен подтверждённый Full (strict).")
	}
	return msgs
}
func (s *LocalReality) reviewWebDelivery(ctx context.Context, project string, doc map[string]any, d *wsDelivery, nodes map[string]nodeMeta) {
	results := s.inspectOrigins(ctx, project, d, nodes)
	if len(results) == 0 {
		return
	}
	doc["websocket_checks"] = results
	seen := map[string]bool{}
	for _, item := range results {
		for _, msg := range item.problems(nodes[item.Node]) {
			if seen[msg] {
				continue
			}
			seen[msg] = true
			bindingIssue(doc, nodes[item.Node], item.Block, "flow.ws_origin", "error", msg)
		}
	}
}
