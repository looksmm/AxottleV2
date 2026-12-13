package franchise

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"sort"
	"time"
)

// A distinct signature prevents an older manager treating a removal as a bind.
// No Cloudflare credential or registry proof ever leaves the manager.
type routePlan struct {
	Host, Stamp, Record string
	DNS                 bool
}
type routeCommand struct {
	Owner, Host, Stamp, Record string
	Issued                     int64
}
type zonePlan struct {
	Suffix, Control, Connection string
	Routes                      []routePlan
}

var errRelease = errors.New("Не удалось проверить домены. Проверьте версию и доступность службы привязки.")

func zonesFor(pid string, hosts []string) ([]zone, error) {
	path := os.Getenv("AXOTTLE_FRANCHISE_ZONES")
	if path == "" || len(hosts) == 0 {
		return nil, nil
	}
	raw, e := os.ReadFile(path)
	var zs, matched []zone
	if e != nil || json.Unmarshal(raw, &zs) != nil || len(zs) == 0 {
		return nil, errRelease
	}
	for _, z := range zs {
		for _, host := range hosts {
			if !z.manages(host) {
				continue
			}
			if z.Project != pid || !domainRE.MatchString(z.Control) || !domainRE.MatchString(z.Suffix) {
				return nil, errRelease
			}
			matched = append(matched, z)
			break
		}
	}
	return matched, nil
}

func (z zone) cleanup(ctx context.Context, id string, p routePlan) ([]routePlan, error) {
	key, e := readSecret(z.KeyFile)
	if e != nil || len(key) < 32 {
		return nil, errRelease
	}
	cmd := routeCommand{Owner: hash(z.Project + "/" + id), Host: p.Host, Stamp: p.Stamp, Record: p.Record, Issued: time.Now().Unix()}
	raw := Encode(cmd)
	req, e := http.NewRequestWithContext(ctx, "POST", "https://"+z.Control+bindPath, bytes.NewReader(raw))
	if e != nil {
		return nil, errRelease
	}
	req.Header.Set("X-Axottle-Cleanup", sign(key, append([]byte("cleanup\n"), raw...)))
	req.Header.Set("Content-Type", "application/json")
	res, e := domainClient().Do(req)
	if e != nil {
		return nil, errRelease
	}
	defer res.Body.Close()
	var reply struct{ Routes []routePlan }
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&reply) != nil || reply.Routes == nil {
		return nil, errRelease
	}
	for _, entry := range reply.Routes {
		if !z.manages(entry.Host) || len(entry.Stamp) != 64 {
			return nil, errRelease
		}
	}
	return reply.Routes, nil
}

func (m *manager) inspectRoute(ctx context.Context, host string, v route) (routePlan, string, error) {
	p := routePlan{Host: host}
	if !m.allowed(binding{Host: host, External: v.External, Owner: v.Owner}) || len(v.Proof) != 64 {
		return p, "", errTaken
	}
	stamp := host + "/" + v.Owner + "/" + v.External + "/" + v.Proof
	// Adopted names predate this service. Their DNS always stays intact.
	for _, h := range m.Existing {
		if h == host {
			p.Stamp = sign(m.key, []byte(stamp))
			return p, "", nil
		}
	}
	token, err := readSecret(m.TokenFile)
	if err != nil {
		return p, "", errDNS
	}
	items, err := m.cf(ctx, token, host, nil)
	if err != nil {
		return p, "", errDNS
	}
	var id string
	for _, item := range items {
		if item.Name != host || item.Type != "A" || item.Content != m.IP || item.Proxied || item.Comment != "axottle-"+sign(m.key, []byte(host+"/"+v.External+"/"+v.Owner))[:32] {
			continue
		}
		if _, e := hex.DecodeString(item.ID); e != nil || len(item.ID) != 32 || id != "" {
			return p, "", errDNS
		}
		id = item.ID
	}
	p.Stamp = sign(m.key, []byte(stamp))
	if id != "" {
		p.Record = sign(m.key, []byte(stamp+"/"+id))
	}
	p.DNS = id != ""
	return p, id, nil
}

func (m *manager) cleanup(w http.ResponseWriter, r *http.Request, b []byte, readErr error) {
	var cmd routeCommand
	now := time.Now().Unix()
	if readErr != nil || !hmac.Equal([]byte(r.Header.Get("X-Axottle-Cleanup")), []byte(sign(m.key, append([]byte("cleanup\n"), b...)))) || json.Unmarshal(b, &cmd) != nil || cmd.Issued < now-60 || cmd.Issued > now+60 || len(cmd.Owner) != 64 || (cmd.Host == "") != (cmd.Stamp == "") {
		w.WriteHeader(403)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	list, e := readRoutes(m.Registry)
	if e != nil {
		w.WriteHeader(503)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	result := []routePlan{}
	if cmd.Host == "" {
		for h, entry := range list {
			if entry.Owner != cmd.Owner {
				continue
			}
			p, _, e := m.inspectRoute(ctx, h, entry)
			if e != nil {
				w.WriteHeader(502)
				return
			}
			result = append(result, p)
		}
		sort.Slice(result, func(i, j int) bool { return result[i].Host < result[j].Host })
	} else if entry, exists := list[cmd.Host]; exists {
		if entry.Owner != cmd.Owner {
			w.WriteHeader(409)
			return
		}
		p, id, e := m.inspectRoute(ctx, cmd.Host, entry)
		if e != nil {
			w.WriteHeader(502)
			return
		}
		// A failed registry write after a successful DNS delete is retriable.
		if !hmac.Equal([]byte(p.Stamp), []byte(cmd.Stamp)) || id != "" && !hmac.Equal([]byte(p.Record), []byte(cmd.Record)) {
			w.WriteHeader(409)
			return
		}
		if id != "" {
			token, err := readSecret(m.TokenFile)
			if err != nil {
				w.WriteHeader(502)
				return
			}
			_, _ = m.recordRequest(ctx, token, cmd.Host, nil, id)
			if _, still, err := m.inspectRoute(ctx, cmd.Host, entry); err != nil || still != "" {
				w.WriteHeader(502)
				return
			}
		}
		delete(list, cmd.Host)
		if saveRoutes(m.Registry, list) != nil {
			w.WriteHeader(503)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(obj{"Routes": result})
}
