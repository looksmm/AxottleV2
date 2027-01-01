package franchise

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

const nestedWire = `[{"remarks":"Mobile","outbounds":[{"protocol":"vless","tag":"AXO_LAB_R_",
"settings":{"vnext":[{"address":"entry.example.org","port":443,"users":[{"id":"00000000-0000-c350-8000-000000000001","encryption":"none"}]}]},
"streamSettings":{"network":"xhttp","security":"tls","tlsSettings":{"serverName":"entry.example.org"},
"xhttpSettings":{"mode":"auto","path":"/lab","extra":{"xmux":{"hKeepAlivePeriod":30}}}}}]}]`

func TestGatewayOptInXray(t *testing.T) {
	const domain, short, owner = "shop.example.org", "sample", "11111111-1111-1111-1111-111111111111"
	const query = "?axottle_xray=flat"
	active := account{ShortUUID: short, Status: "ACTIVE", ExpireAt: time.Now().Add(time.Hour), ExternalSquadUUID: owner}
	api := roundtrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/users/by-short-uuid/sample" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatal("unexpected API request")
		}
		rec := httptest.NewRecorder()
		json.NewEncoder(rec).Encode(obj{"response": active})
		return rec.Result(), nil
	})
	upstream, _ := url.Parse("https://page.example.org")
	calls, status, body := 0, 200, nestedWire
	var last *http.Request
	proxy := &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) { p.SetURL(upstream) }, ModifyResponse: pageResponse,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(502) },
		Transport: roundtrip(func(r *http.Request) (*http.Response, error) {
			last = r
			calls++
			if r.URL.Path != "/sub/sample" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Hwid") != "device" {
				t.Fatal("wrong upstream identity")
			}
			rec := httptest.NewRecorder()
			rec.Header().Set("ETag", "obsolete")
			rec.Header().Set("X-Axottle-Xray-Format", "untrusted")
			rec.Header().Set("Subscription-Userinfo", "total=0")
			rec.Header().Set("Content-Length", strconv.Itoa(len(body)))
			rec.WriteHeader(status)
			io.WriteString(rec, body)
			resp := rec.Result()
			resp.Request = r
			return resp, nil
		})}
	g := gate{transport: api, domains: map[string]string{domain: owner}, prefix: "sub", page: proxy, api: remote{"https://panel.example.org/api", "fixture"}}
	fetch := func(query, app string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "https://"+domain+"/"+short+query, nil)
		req.Header.Set("User-Agent", app)
		req.Header.Set("X-Hwid", "device")
		req.Header.Set("Accept-Encoding", "gzip")
		res := httptest.NewRecorder()
		g.ServeHTTP(res, req)
		return res
	}
	flat := fetch(query, "Happ")
	if calls != 1 || last.Header.Get("Accept-Encoding") != "identity" || last.URL.RawQuery != "" || flat.Code != 200 ||
		flat.Header().Get("X-Axottle-Xray-Format") != "flat" || flat.Header().Get("ETag") != "" ||
		flat.Header().Get("Cache-Control") != "private, no-store" || flat.Header().Get("Subscription-Userinfo") != "total=0" ||
		flat.Header().Get("Content-Length") != strconv.Itoa(flat.Body.Len()) || strings.Contains(flat.Body.String(), "vnext") ||
		!strings.Contains(flat.Body.String(), `"hKeepAlivePeriod":30`) {
		t.Fatal("missing isolated response conversion")
	}
	for _, tc := range [][2]string{{"", "Happ"}, {query, "Mozilla"}, {query + "&other=1", "Happ"}} {
		r := fetch(tc[0], tc[1])
		if r.Code != 200 || r.Body.String() != nestedWire || r.Header().Get("X-Axottle-Xray-Format") != "" {
			t.Fatal("unrequested change")
		}
	}
	for _, active.Status = range []string{"EXPIRED", "DISABLED", "LIMITED"} {
		r := fetch(query, "INCY")
		if r.Body.String() != nestedWire || r.Header().Get("X-Axottle-Xray-Format") != "" {
			t.Fatal("inactive account changed")
		}
	}
	active.Status = "ACTIVE"
	body = "device notice"
	for _, status = range []int{200, 403, 429, 503} {
		r := fetch(query, "INCY")
		if r.Code != status || r.Body.String() != body || r.Header().Get("X-Axottle-Xray-Format") != "" {
			t.Fatal("upstream restriction changed")
		}
	}
	status, body = 200, strings.Replace(nestedWire, `"port":443`, `"port":443,"port":8443`, 1)
	if r := fetch(query, "v2rayNG"); r.Code != 502 || strings.Contains(r.Body.String(), "entry.example.org") {
		t.Fatal("ambiguous response reached client")
	}
	active.ExternalSquadUUID = "other"
	before := calls
	if r := fetch(query, "Happ"); r.Code != 404 || calls != before {
		t.Fatal("unrelated account accessed")
	}
}

func TestGatewayXrayHonorsIntegrity(t *testing.T) {
	for key, value := range map[string]string{"Content-MD5": "a", "Content-Digest": "b", "Digest": "c", "Signature": "d", "Content-Range": "bytes 1-3/4", "Content-Encoding": "gzip", "Cache-Control": "private, no-transform"} {
		res := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(nestedWire)), Header: http.Header{}}
		res.Header.Set(key, value)
		if flatPageResponse(res) == nil {
			t.Error("transformed response with", key)
		}
		res.Body.Close()
	}
}
