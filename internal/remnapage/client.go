// Package remnapage accesses the subscription page configuration resource.
// This API is separate from response rules, links and subscription templates.
package remnapage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const path = "/subscription-page-configs"

type Object = map[string]any
type Client struct{ Base, Token string }
type Page struct {
	ID     string `json:"uuid"`
	Name   string `json:"name"`
	Config Object `json:"config,omitempty"`
}

var (
	idPattern   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	ErrConflict = errors.New("Страница изменилась в Remnawave. Обновите данные перед сохранением.")
	ErrInvalid  = errors.New("Не удалось прочитать конфигурацию страницы Remnawave.")
	client      = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
)

func (c Client) request(ctx context.Context, method, suffix string, body any, dst any) error {
	return c.resource(ctx, method, path+suffix, body, dst)
}

func (c Client) resource(ctx context.Context, method, resource string, body any, dst any) error {
	base := strings.TrimSuffix(strings.TrimRight(c.Base, "/"), "/api")
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || c.Token == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("Проверьте подключение Remnawave.")
	}
	var input io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return ErrInvalid
		}
		input = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+"/api"+resource, input)
	if err != nil {
		return ErrInvalid
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return errors.New("Remnawave не ответил на запрос страницы.")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("Remnawave вернул HTTP %d при обращении к странице подписок.", res.StatusCode)
	}
	if dst == nil {
		return nil
	}
	var env struct {
		Response json.RawMessage `json:"response"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&env) != nil || len(env.Response) == 0 {
		return ErrInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(env.Response))
	dec.UseNumber()
	if dec.Decode(dst) != nil {
		return ErrInvalid
	}
	return nil
}

func (c Client) List(ctx context.Context) ([]Page, error) {
	var response struct {
		Configs []Page `json:"configs"`
	}
	if err := c.request(ctx, "GET", "", nil, &response); err != nil {
		return nil, err
	}
	if response.Configs == nil {
		return nil, ErrInvalid
	}
	for i, p := range response.Configs {
		if !idPattern.MatchString(p.ID) {
			return nil, ErrInvalid
		}
		response.Configs[i].Config = nil
	}
	return response.Configs, nil
}
func (c Client) Get(ctx context.Context, id string) (Page, error) {
	if !idPattern.MatchString(id) {
		return Page{}, ErrInvalid
	}
	var p Page
	if err := c.request(ctx, "GET", "/"+id, nil, &p); err != nil {
		return Page{}, err
	}
	if p.ID != id || p.Config == nil {
		return Page{}, ErrInvalid
	}
	return p, nil
}
func Hash(v any) string {
	data, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// Update re-reads on both sides of PATCH. Never replay a possibly accepted write.
func (c Client) Update(ctx context.Context, id, expected string, next Object) (Page, error) {
	p, err := c.Get(ctx, id)
	if err != nil {
		return Page{}, err
	}
	if Hash(p.Config) != expected {
		return Page{}, ErrConflict
	}
	if next == nil {
		return Page{}, ErrInvalid
	}
	if Hash(next) == expected {
		return p, nil
	}
	writeErr := c.request(ctx, "PATCH", "", Object{"uuid": id, "config": next}, nil)
	actual, err := c.Get(ctx, id)
	if err == nil && Hash(actual.Config) == Hash(next) {
		return actual, nil
	}
	if writeErr != nil {
		return Page{}, writeErr
	}
	return Page{}, errors.New("Remnawave не подтвердил точное сохранение. Перечитайте страницу перед следующей правкой.")
}
