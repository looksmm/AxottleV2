package geoassets

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// Read only selected entries of the verified Xray GeoSiteList and GeoIPList.
// A wire field is either a varint or a length-delimited value in these schemas.
func fields(buf []byte, visit func(int, uint64, []byte) error) error {
	for len(buf) > 0 {
		key, n := binary.Uvarint(buf)
		if n <= 0 || key < 8 {
			return badData
		}
		buf = buf[n:]
		v, n := binary.Uvarint(buf)
		if n <= 0 {
			return badData
		}
		buf = buf[n:]
		var b []byte
		switch key & 7 {
		case 0:
		case 2:
			if v > uint64(len(buf)) {
				return badData
			}
			b, buf = buf[:v], buf[v:]
		default:
			return badData
		}
		if err := visit(int(key>>3), v, b); err != nil {
			return err
		}
	}
	return nil
}

type matchers map[string][]string

func (m matchers) entry(domain bool, b []byte) error {
	var number uint64
	var data []byte
	if err := fields(b, func(k int, v uint64, x []byte) error {
		if (k == 1) == domain && k <= 2 {
			if x != nil {
				return badData
			}
			number = v
		} else if k <= 2 {
			data = x
		}
		return nil
	}); err != nil {
		return err
	}
	if len(data) == 0 {
		return badData
	}
	if !domain {
		addr, ok := netip.AddrFromSlice(data)
		if !ok || number > uint64(addr.BitLen()) {
			return badData
		}
		m["ip_cidr"] = append(m["ip_cidr"], netip.PrefixFrom(addr, int(number)).Masked().String())
		return nil
	}
	if number > 3 || !utf8.Valid(data) || len(data) > 16384 {
		return badData
	}
	k := []string{"domain_keyword", "domain_regex", "domain_suffix", "domain"}[number]
	m[k] = append(m[k], string(data))
	return nil
}

func (m matchers) expand(src io.Reader, file File, groups map[string]bool, domain bool) error {
	h := sha256.New()
	rd := bufio.NewReaderSize(io.TeeReader(io.LimitReader(src, file.Size+1), h), 64<<10)
	for {
		tag, err := rd.ReadByte()
		if err == io.EOF {
			break
		}
		if err != nil || tag != 10 {
			return badData
		}
		size, e := binary.ReadUvarint(rd)
		if e != nil || size < 3 || size > maxSize {
			return badData
		}
		code, e := rd.Peek(2)
		if e != nil || code[0] != 10 || code[1] > 100 || uint64(code[1])+2 > size {
			return badData
		}
		l := int(code[1]) + 2
		prefix, e := rd.Peek(l)
		if e != nil {
			return badData
		}
		name := strings.ToLower(string(prefix[2:]))
		if _, ok := groups[name]; !ok {
			if _, e = rd.Discard(int(size)); e != nil {
				return badData
			}
			continue
		}
		buf := make([]byte, size)
		if _, e = io.ReadFull(rd, buf); e != nil {
			return badData
		}
		if e = fields(buf[l:], func(k int, v uint64, b []byte) error {
			if !domain && k == 3 && v != 0 {
				return errors.New("Инвертированную группу GeoIP нельзя перенести без изменения смысла.")
			}
			if k == 2 {
				if err := m.entry(domain, b); err != nil {
					return err
				}
				groups[name] = true
			}
			return nil
		}); e != nil {
			return e
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != file.SHA256 {
		return errors.New("Изменился SHA-256 базы. Проверьте релиз заново.")
	}
	for group, found := range groups {
		if !found {
			return fmt.Errorf("Группа %s пуста или отсутствует.", group)
		}
	}
	return nil
}

type providers struct {
	Sing, Clash []byte
	Count       int
	Regex       int
	ClashIssue  string
	LegacyIssue string
}

var providerCache struct {
	sync.Mutex
	key       string
	data      providers
	groupKeys [2]string
	groups    [2]matchers
}

func compileProviders(ctx context.Context, s state) (providers, error) {
	var out providers
	key := digest([]any{s.Policy, s.Release.Site.SHA256, s.Release.IP.SHA256})
	providerCache.Lock()
	defer providerCache.Unlock()
	if providerCache.key == key {
		return providerCache.data, nil
	}
	m := matchers{}
	groups := []map[string]bool{{}, {}}
	for _, d := range s.Policy.Domains {
		kind, val, _ := strings.Cut(d, ":")
		if d == RussianZones {
			m["domain_suffix"] = append(m["domain_suffix"], "ru", "su", "xn--p1ai")
			continue
		}
		switch kind {
		case "geosite":
			groups[0][val] = false
		case "domain":
			m["domain_suffix"] = append(m["domain_suffix"], val)
		case "full":
			m["domain"] = append(m["domain"], val)
		default:
			return out, badData
		}
	}
	for _, ip := range s.Policy.IPs {
		if group, ok := strings.CutPrefix(ip, "geoip:"); ok {
			groups[1][group] = false
			continue
		}
		if a, err := netip.ParseAddr(ip); err == nil {
			ip = netip.PrefixFrom(a, a.BitLen()).String()
		}
		m["ip_cidr"] = append(m["ip_cidr"], ip)
	}
	for i, f := range []File{s.Release.Site, s.Release.IP} {
		if len(groups[i]) == 0 {
			continue
		}
		if !versionPattern.MatchString(s.Release.Tag) || f.Size <= 0 || f.Size > maxSize || f.URL != "https://github.com/"+repo+"/releases/download/"+s.Release.Tag+"/"+[]string{"geosite.dat", "geoip.dat"}[i] {
			return out, badData
		}
		// Keep only the selected verified groups. An edit to one literal
		// domain should not fetch both release files again.
		groupKey := digest([]any{f.SHA256, groups[i]})
		selected := providerCache.groups[i]
		if providerCache.groupKeys[i] != groupKey {
			selected = matchers{}
			raw, e := fetch(ctx, f.URL)
			if e != nil {
				return out, e
			}
			e = selected.expand(raw, f, groups[i], i == 0)
			raw.Close()
			if e != nil {
				return out, e
			}
			total := 0
			for _, vals := range selected {
				total += len(vals)
			}
			if total <= 200000 {
				providerCache.groups[i], providerCache.groupKeys[i] = selected, groupKey
			}
		}
		for k, vals := range selected {
			m[k] = append(m[k], vals...)
		}
	}
	kinds := []string{"domain", "domain_suffix", "domain_keyword", "domain_regex", "ip_cidr"}
	var yaml strings.Builder
	yaml.WriteString("payload:\n")
	var rules []object
	for i, k := range kinds {
		if len(m[k]) == 0 {
			continue
		}
		slices.Sort(m[k])
		vals := slices.Compact(m[k])
		// Separate destination domain and IP predicates so either can match.
		rules = append(rules, object{k: vals})
		out.Count += len(vals)
		for _, v := range vals {
			typ := []string{"DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD", "DOMAIN-REGEX", "IP-CIDR"}[i]
			if k == "ip_cidr" && strings.Contains(v, ":") {
				typ = "IP-CIDR6"
			}
			if k == "domain_regex" {
				out.Regex++
				out.LegacyIssue = "В наборе есть регулярные выражения. Используйте Mihomo вместо классического Clash."
				// Classical providers split predicates at commas. Expand the bounded
				// repetition used by geosite:private without changing its language.
				v = strings.ReplaceAll(v, "[a-z0-9-]{0,61}", "(?:[a-z0-9-]?){61}")
				if _, err := regexp.Compile(v); err != nil {
					return out, errors.New("Регулярное выражение из базы несовместимо с RE2.")
				}
			}
			if strings.ContainsAny(v, ",\r\n") || strings.TrimSpace(v) != v {
				out.ClashIssue = "Часть правил нельзя безопасно представить в формате Clash. Измените набор групп."
			}
			yaml.WriteString("  - " + strconv.Quote(typ+","+v) + "\n")
		}
	}
	if out.Count == 0 && s.Policy.Default && len(s.Policy.Domains)+len(s.Policy.IPs) == 0 {
		// Clear a previously published Direct list without retaining stale matches.
		return providers{Sing: []byte(`{"version":2,"rules":[]}`), Clash: []byte("payload: []\n")}, nil
	}
	if out.Count == 0 {
		return out, errors.New("Добавьте хотя бы один домен или IP в Direct.")
	}
	out.Sing, _ = json.Marshal(object{"version": 2, "rules": rules})
	out.Clash = []byte(yaml.String())
	providerCache.key, providerCache.data = key, out
	return out, nil
}
