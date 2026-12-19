package flowconfig

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"strings"
)

// CDNProbe checks the HTTP part of the path. The larger probe exercises
// the same header size as one XHTTP upload chunk, without any user data.
func CDNProbe(ctx context.Context, address, path string, large bool) (*http.Request, string, error) {
	if !WebDomain(address) || !cdnPath.MatchString(path) {
		return nil, "", errors.New("Некорректный адрес или путь CDN.")
	}
	nonce := rand.Text()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+address+path+"/health?probe="+nonce, nil)
	if err != nil {
		return nil, "", err
	}
	if large {
		req.Header.Set("X-Axottle-Check", strings.Repeat("x", YandexChunkSize))
	}
	return req, nonce, nil
}

func ValidCDNAnswer(resp *http.Response, path, nonce string) bool {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil || resp.StatusCode != 200 || resp.ProtoMajor != 2 || string(body) != path+":"+nonce {
		return false
	}
	for _, key := range []string{"Cache-Status", "X-Cache", "X-Cache-Status"} {
		if strings.Contains(strings.ToUpper(resp.Header.Get(key)), "HIT") {
			return false
		}
	}
	for _, header := range resp.Header.Values("Cache-Control") {
		for _, directive := range strings.Split(header, ",") {
			if strings.EqualFold(strings.TrimSpace(directive), "no-store") {
				return true
			}
		}
	}
	return false
}
