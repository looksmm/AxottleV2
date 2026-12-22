package franchise

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const bindPath = "/.well-known/axottle-franchise-bind"

var labelRE = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")
var errDomain = errors.New("Служба привязки недоступна. Проверьте параметры управляемой зоны на сервере.")
var errTaken = errors.New("Поддомен уже используется или зарезервирован. Выберите другое имя.")
var errDNS = errors.New("Не удалось подтвердить запись DNS. Проверьте доступ службы привязки к зоне.")
var errProof = errors.New("HTTPS работает, но домен обслуживает другая страница или он привязан к другому скваду.")

type zone struct {
	Suffix, Project, Connection, Control, KeyFile string
}

func (z zone) manages(host string) bool {
	return z.Suffix != "" && strings.HasSuffix(host, "."+z.Suffix) && labelRE.MatchString(strings.TrimSuffix(host, "."+z.Suffix))
}

type binding struct {
	Host, External, Owner string
	Issued                int64
}
type route struct{ External, Owner, Proof string }
type routes map[string]route

func readSecret(file string) (string, error) {
	st, e := os.Stat(file)
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 65536 {
		return "", errDomain
	}
	b, e := os.ReadFile(file)
	if e != nil || len(bytes.TrimSpace(b)) == 0 {
		return "", errDomain
	}
	return strings.TrimSpace(string(b)), nil
}
func sign(key string, data []byte) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write(data)
	return hex.EncodeToString(mac.Sum(nil))
}
func (s Service) bindDomain(ctx context.Context, pid, id string, c Config) error {
	var proof string
	if c.PartnerDomain {
		var e error
		proof, e = s.approvePartner(ctx, pid, id, c, net.DefaultResolver)
		if e != nil {
			return e
		}
	} else if file := os.Getenv("AXOTTLE_FRANCHISE_ZONES"); file != "" {
		var zones []zone
		raw, e := os.ReadFile(file)
		if e != nil || json.Unmarshal(raw, &zones) != nil || len(zones) == 0 {
			return errDomain
		}
		for _, z := range zones {
			if !strings.HasSuffix(c.Domain, "."+z.Suffix) {
				continue
			}
			if z.Connection != c.Connection || z.Project != pid || !z.manages(c.Domain) {
				return errors.New("Эта зона недоступна проекту или имя содержит несколько поддоменов.")
			}
			if !domainRE.MatchString(z.Control) || c.Domain == z.Control {
				return errTaken
			}
			key, e := readSecret(z.KeyFile)
			if e != nil || len(key) < 32 {
				return errDomain
			}
			raw = Encode(binding{Host: c.Domain, External: c.External, Owner: hash(pid + "/" + id), Issued: time.Now().Unix()})
			req, e := http.NewRequestWithContext(ctx, "POST", "https://"+z.Control+bindPath, bytes.NewReader(raw))
			if e != nil {
				return errDomain
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Axottle-Binding", sign(key, raw))
			res, e := domainClient().Do(req)
			if e != nil {
				return errDomain
			}
			defer res.Body.Close()
			switch res.StatusCode {
			case 409:
				return errTaken
			case 502:
				return errDNS
			case 200:
				b, e := io.ReadAll(io.LimitReader(res.Body, 65))
				if e != nil || len(b) != 64 {
					return errDomain
				}
				if _, e = hex.DecodeString(string(b)); e != nil {
					return errDomain
				}
				proof = string(b)
			default:
				return errDomain
			}
			break
		}
	}
	// Never publish until the public endpoint proves that it serves the exact
	// binding, even if the manager already acknowledged the DNS write.
	e := verifyGateway(ctx, c, proof)
	if e != nil && proof != "" {
		for _, delay := range []time.Duration{time.Second, 2 * time.Second} {
			select {
			case <-ctx.Done():
				return errDomain
			case <-time.After(delay):
			}
			if e = verifyGateway(ctx, c, proof); e == nil {
				break
			}
		}
		if e != nil {
			return errors.New("Запись закреплена. " + e.Error() + " Повторите проверку после обновления DNS.")
		}
	}
	return e
}

type manager struct {
	Zone, IP, ZoneID, KeyFile, TokenFile, Registry, Listen string
	Reserved, Existing                                     []string
	mu                                                     sync.Mutex
	key                                                    string
	client                                                 *http.Client
}

func (m *manager) allowed(v binding) bool {
	if !(zone{Suffix: m.Zone}).manages(v.Host) || !uuidRE.MatchString(v.External) || len(v.Owner) != 64 {
		return false
	}
	if _, e := hex.DecodeString(v.Owner); e != nil {
		return false
	}
	for _, n := range m.Reserved {
		if n == v.Host {
			return false
		}
	}
	return true
}

func readRoutes(path string) (routes, error) {
	data, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	var list routes
	if json.Unmarshal(data, &list) != nil || list == nil {
		return nil, errDomain
	}
	return list, nil
}
func saveRoutes(path string, list routes) error {
	dir := filepath.Dir(path)
	f, e := os.CreateTemp(dir, ".routes-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(Encode(list)); e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e == nil {
		e = os.Rename(f.Name(), path)
	}
	if e != nil {
		return e
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}

type record struct {
	ID      string `json:"id,omitempty"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
	TTL     int    `json:"ttl"`
	Comment string `json:"comment"`
}

func (m *manager) cf(ctx context.Context, token, host string, create *record) ([]record, error) {
	return m.recordRequest(ctx, token, host, create, "")
}
func (m *manager) recordRequest(ctx context.Context, token, host string, create *record, remove string) ([]record, error) {
	endpoint := "https://api.cloudflare.com/client/v4/zones/" + m.ZoneID + "/dns_records"
	method := "GET"
	var body io.Reader
	if remove != "" {
		method = "DELETE"
		endpoint += "/" + remove
	} else if create == nil {
		endpoint += "?name=" + url.QueryEscape(host) + "&per_page=100"
	} else {
		method = "POST"
		body = bytes.NewReader(Encode(create))
	}
	req, e := http.NewRequestWithContext(ctx, method, endpoint, body)
	if e != nil {
		return nil, errDNS
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, e := m.client.Do(req)
	if e != nil {
		return nil, errDNS
	}
	defer res.Body.Close()
	var env struct {
		Success bool
		Result  json.RawMessage
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&env) != nil || !env.Success {
		return nil, errDNS
	}
	if create != nil || remove != "" {
		return nil, nil
	}
	var items []record
	if json.Unmarshal(env.Result, &items) != nil || items == nil {
		return nil, errDNS
	}
	return items, nil
}

// Binding never replaces or deletes a DNS record. Recovery after an ambiguous create
// requires the exact ownership comment or an explicitly preapproved name.
func (m *manager) dns(ctx context.Context, v binding) error {
	token, e := readSecret(m.TokenFile)
	if e != nil {
		return errDNS
	}
	want := record{Name: v.Host, Type: "A", Content: m.IP, TTL: 120, Comment: "axottle-" + sign(m.key, []byte(v.Host+"/"+v.External+"/"+v.Owner))[:32]}
	existing, e := m.cf(ctx, token, v.Host, nil)
	if e != nil {
		return e
	}
	if len(existing) == 0 {
		_, _ = m.cf(ctx, token, v.Host, &want)
		existing, e = m.cf(ctx, token, v.Host, nil)
		if e != nil || len(existing) == 0 {
			return errDNS
		}
	}
	if len(existing) != 1 {
		return errTaken
	}
	cur := existing[0]
	if cur.Name != want.Name || cur.Type != "A" || cur.Content != m.IP || cur.Proxied {
		return errTaken
	}
	if cur.Comment == want.Comment {
		return nil
	}
	for _, h := range m.Existing {
		if h == v.Host {
			return nil
		}
	}
	return errTaken
}

func (m *manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != "POST" || r.URL.Path != bindPath || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 2048))
	if r.Header.Get("X-Axottle-Cleanup") != "" {
		m.cleanup(w, r, b, e)
		return
	}
	var v binding
	now := time.Now().Unix()
	if e != nil || !hmac.Equal([]byte(r.Header.Get("X-Axottle-Binding")), []byte(sign(m.key, b))) || json.Unmarshal(b, &v) != nil || v.Issued < now-60 || v.Issued > now+60 {
		w.WriteHeader(403)
		return
	}
	if !m.allowed(v) {
		w.WriteHeader(409)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	list, e := readRoutes(m.Registry)
	if e != nil {
		w.WriteHeader(503)
		return
	}
	entry, exists := list[v.Host]
	if exists && (entry.Owner != v.Owner || entry.External != v.External) {
		w.WriteHeader(409)
		return
	}
	for _, old := range list {
		if (old.External == v.External) != (old.Owner == v.Owner) {
			w.WriteHeader(409)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	if e = m.dns(ctx, v); e != nil {
		if errors.Is(e, errTaken) {
			w.WriteHeader(409)
		} else {
			w.WriteHeader(502)
		}
		return
	}
	if !exists {
		entry = route{v.External, v.Owner, uid() + uid()}
		list[v.Host] = entry
		if saveRoutes(m.Registry, list) != nil {
			w.WriteHeader(503)
			return
		}
	}
	w.Header().Set("Content-Type", "text/plain")
	io.WriteString(w, entry.Proof)
}

func RunManager(ctx context.Context) error {
	data, e := os.ReadFile(os.Getenv("AXOTTLE_FRANCHISE_MANAGER"))
	var m manager
	if e != nil || json.Unmarshal(data, &m) != nil || !domainRE.MatchString(m.Zone) || net.ParseIP(m.IP).To4() == nil || len(m.ZoneID) != 32 {
		return errDomain
	}
	if _, e = hex.DecodeString(m.ZoneID); e != nil {
		return errDomain
	}
	if m.key, e = readSecret(m.KeyFile); e != nil || len(m.key) < 32 {
		return errDomain
	}
	if _, e = readSecret(m.TokenFile); e != nil {
		return errDomain
	}
	if _, e = readRoutes(m.Registry); e != nil {
		return errDomain
	}
	m.client = &http.Client{Timeout: 6 * time.Second, CheckRedirect: remoteClient.CheckRedirect}
	return serveGate(ctx, m.Listen, &m)
}

// ManagedZones exposes only the suffixes available in this project, never
// the control endpoints, other projects or the location of their credentials.
func ManagedZones(pid string) map[string][]string {
	out := map[string][]string{}
	raw, e := os.ReadFile(os.Getenv("AXOTTLE_FRANCHISE_ZONES"))
	var zones []zone
	if e != nil || json.Unmarshal(raw, &zones) != nil {
		return out
	}
	for _, z := range zones {
		if z.Project == pid && domainRE.MatchString(z.Suffix) {
			out[z.Connection] = append(out[z.Connection], z.Suffix)
		}
	}
	return out
}
