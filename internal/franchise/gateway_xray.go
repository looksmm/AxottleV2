package franchise

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/looksmm/AxottleV2/internal/xraycfg"
)

// Bound temporary buffers independently of the ordinary subscription path.
var copySlots = make(chan struct{}, 2)

// Called only for an explicitly requested copy after domain, account and
// squad checks. Never fetch the URL a second time or cache the user's JSON.
func flatPageResponse(res *http.Response) error {
	if res.StatusCode != http.StatusOK {
		if res.StatusCode == http.StatusPartialContent {
			return errRemote
		}
		return nil
	}
	h := res.Header
	for _, name := range []string{"Content-Range", "Content-MD5", "Digest", "Content-Digest", "Repr-Digest", "Signature", "Signature-Input"} {
		if len(h.Values(name)) != 0 {
			return errRemote
		}
	}
	if encoding := h.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return errRemote
	}
	if len(h.Values("Content-Encoding")) > 1 || len(res.Trailer) > 0 ||
		strings.Contains(strings.ToLower(strings.Join(h.Values("Cache-Control"), ",")), "no-transform") ||
		res.ContentLength > xraycfg.MaxSubscriptionBytes {
		return errRemote
	}
	select {
	case copySlots <- struct{}{}:
		defer func() { <-copySlots }()
	default:
		return errRemote
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, xraycfg.MaxSubscriptionBytes+1))
	if err != nil || len(body) > xraycfg.MaxSubscriptionBytes || len(res.Trailer) > 0 {
		return errRemote
	}
	// Remnawave can return a plain-text device notice with HTTP 200.
	// Forward it unchanged, without asserting a converted profile.
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '[' && trimmed[0] != '{' {
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(body))
		return nil
	}
	flat, _, err := xraycfg.FlatSubscription(body)
	if err != nil {
		return errRemote
	}
	res.Body.Close()
	res.Body = io.NopCloser(bytes.NewReader(flat))
	res.ContentLength = int64(len(flat))
	res.TransferEncoding = nil
	h.Del("Content-Encoding")
	h.Del("Accept-Ranges")
	h.Set("Content-Length", strconv.Itoa(len(flat)))
	h.Set("X-Axottle-Xray-Format", "flat")
	return nil
}
