package franchise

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
	"time"
)

var remoteClient = &http.Client{Timeout: 9 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var errRemote = errors.New("Не удалось подтвердить ответ Remnawave.")
var errMissing = errors.New("Пользователь не найден.")

type remote struct{ base, token string }

func (s Service) remna(ctx context.Context, pid, cid string) (remote, error) {
	if s.Resolve == nil || s.Vault == nil || cid == "" {
		return remote{}, ErrUnavailable
	}
	id, b, t, e := s.Resolve(ctx, pid, cid)
	if e != nil || id != cid || t == "" {
		return remote{}, errors.New("Подключение Remnawave не найдено в проекте.")
	}
	return remote{strings.TrimSuffix(strings.TrimRight(b, "/"), "/api") + "/api", t}, nil
}
func (r remote) call(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(Encode(body))
	}
	req, e := http.NewRequestWithContext(ctx, method, r.base+path, reader)
	if e != nil {
		return errRemote
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	req.Header.Set("Content-Type", "application/json")
	res, e := remoteClient.Do(req)
	if e != nil {
		return errRemote
	}
	defer res.Body.Close()
	if method == "DELETE" && res.StatusCode == http.StatusNoContent {
		return nil
	}
	var env struct {
		Response  json.RawMessage
		ErrorCode string
	}
	if !readProviderJSON(res, 12<<20, &env) {
		return errRemote
	}
	if res.StatusCode == 404 && (env.ErrorCode == "A063" || env.ErrorCode == "A025" && strings.HasPrefix(path, "/users/")) {
		return errMissing
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 || len(env.Response) == 0 || string(env.Response) == "null" || out != nil && json.Unmarshal(env.Response, out) != nil {
		return errRemote
	}
	return nil
}
func (s Service) Catalog(ctx context.Context, pid, cid string) (Catalog, error) {
	r, e := s.remna(ctx, pid, cid)
	if e != nil {
		return Catalog{}, e
	}
	return r.catalog(ctx)
}
func (r remote) catalog(ctx context.Context) (Catalog, error) {
	var in struct{ InternalSquads []Option }
	var ex struct{ ExternalSquads []Option }
	if r.call(ctx, "GET", "/internal-squads", nil, &in) != nil || r.call(ctx, "GET", "/external-squads", nil, &ex) != nil {
		return Catalog{}, errRemote
	}
	out := Catalog{[]Option{}, []Option{}}
	for _, v := range in.InternalSquads {
		if !reserved(v.Name) && uuidRE.MatchString(v.ID) {
			out.Internal = append(out.Internal, v)
		}
	}
	for _, v := range ex.ExternalSquads {
		if !reserved(v.Name) && uuidRE.MatchString(v.ID) {
			out.External = append(out.External, v)
		}
	}
	return out, nil
}

type trafficUsage struct {
	UsedTrafficBytes int64
	OnlineAt         *time.Time
}
type account struct {
	TrafficLimitStrategy                                            string
	UserTraffic                                                     *trafficUsage
	OnlineAt                                                        *time.Time
	ID, TelegramID, TrafficLimitBytes                               int64
	Username, ShortUUID, SubscriptionURL, ExternalSquadUUID, Status string
	ActiveInternalSquads                                            []Option
	HWIDDeviceLimit                                                 int
	ExpireAt                                                        time.Time
}

func userName(id string, chat int64, slot string) string {
	return "f" + hash(fmt.Sprintf("%s/%d/%s", id, chat, slot))[:29] + "_" + slot
}
func (r remote) lookup(ctx context.Context, id string, chat int64, slot string, c Config) (account, error) {
	var v account
	name := userName(id, chat, slot)
	e := r.call(ctx, "GET", "/users/by-username/"+name, nil, &v)
	if e != nil {
		return v, e
	}
	if v.ID <= 0 || v.TelegramID != chat || v.Username != name || v.ExternalSquadUUID != c.External || !idRE.MatchString(v.ShortUUID) {
		return account{}, errors.New("Принадлежность подписки не подтверждена.")
	}
	return v, nil
}
func link(v account, c Config) string {
	if c.Domain != "" {
		return "https://" + c.Domain + "/" + v.ShortUUID
	}
	u, e := url.Parse(v.SubscriptionURL)
	if e != nil || !goodURL(v.SubscriptionURL) || !strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/"+v.ShortUUID) {
		return ""
	}
	return v.SubscriptionURL
}

// Use a persisted absolute expiry. A lost response must never extend an order twice.
func (r remote) ensure(ctx context.Context, id string, chat int64, slot string, c Config, p Plan, until time.Time) (account, error) {
	squads, gb := p.Squads, p.GB
	if slot == "wl" {
		squads, gb = p.Extra, p.ExtraGB
	}
	v, e := r.lookup(ctx, id, chat, slot, c)
	if e != nil && !errors.Is(e, errMissing) {
		return v, e
	}
	if e == nil && v.ExpireAt.After(until) {
		return v, errors.New("Срок в Remnawave изменён вручную. Нужна сверка.")
	}
	if e == nil && v.Status == "DISABLED" {
		return v, errors.New("Пользователь отключён в Remnawave.")
	}
	matches := func(a account) bool {
		if a.Status != "ACTIVE" || !a.ExpireAt.Equal(until) || a.TrafficLimitBytes != int64(gb)<<30 || a.HWIDDeviceLimit != p.Devices || len(a.ActiveInternalSquads) != len(squads) {
			return false
		}
		for _, g := range a.ActiveInternalSquads {
			if !slices.Contains(squads, g.ID) {
				return false
			}
		}
		return true
	}
	if e == nil && matches(v) {
		return v, nil
	}
	data := map[string]any{"expireAt": until.UTC(), "telegramId": chat, "status": "ACTIVE", "trafficLimitBytes": int64(gb) << 30, "hwidDeviceLimit": p.Devices, "activeInternalSquads": squads, "externalSquadUuid": c.External}
	method := "PATCH"
	if e != nil {
		method = "POST"
		data["username"] = userName(id, chat, slot)
	} else {
		data["id"] = v.ID
	}
	var ignored account
	_ = r.call(ctx, method, "/users", data, &ignored)
	a, e := r.lookup(ctx, id, chat, slot, c)
	if e != nil || !matches(a) || link(a, c) == "" {
		return account{}, errRemote
	}
	return a, nil
}
