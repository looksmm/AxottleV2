package franchise

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGatewayIdentityOutage(t *testing.T) {
	const (
		info   = "/api/sub/sample/info"
		byName = "/api/users/by-username/observer"
		byID   = "/api/users/by-short-uuid/sample"
		found  = `{"response":{"isFound":true,"user":{"username":"observer","shortUuid":"sample"}}}`
	)
	valid := string(Encode(obj{"response": account{Username: "observer", ShortUUID: "sample", ExternalSquadUUID: external}}))
	previous := remoteClient
	t.Cleanup(func() { remoteClient = previous })
	for _, path := range []string{info, byName, byID} {
		t.Run(path[1:], func(t *testing.T) {
			success := valid
			missing := `{"response":{"username":"observer","shortUuid":"changed"}}`
			if path == info {
				success = found
				missing = `{"response":{"isFound":false}}`
			}
			for _, tc := range []struct {
				name string
				code int
				body string
				want int
			}{
				{"timeout", 0, "", 503},
				{"unavailable", 503, `{"errorCode":"A025"}`, 503},
				{"denied", 403, "", 503},
				{"not_found", 404, `{"errorCode":"A025"}`, 404},
				{"no_match", 404, `{"errorCode":"A063"}`, 404},
				{"missing_link", 200, missing, 404},
				{"unknown_route", 404, "<html>missing route</html>", 503},
				{"partial", 206, success, 503},
				{"trailing_data", 200, success + "{}", 503},
				{"incomplete", 200, `{"response":{}}`, 503},
				{"empty", 200, `{"response":null}`, 503},
				{"restored", 200, success, 200},
			} {
				t.Run(tc.name, func(t *testing.T) {
					remoteClient = &http.Client{Transport: roundtrip(func(r *http.Request) (*http.Response, error) {
						if r.URL.Path != path {
							if path == byName && r.URL.Path == info {
								return response(found)
							}
							if path == info && r.URL.Path == byName && tc.want == 200 {
								return response(valid)
							}
							t.Fatalf("unexpected lookup %s", r.URL.Path)
						}
						if tc.code == 0 {
							return nil, context.DeadlineExceeded
						}
						res, err := response(tc.body)
						res.StatusCode = tc.code
						return res, err
					})}
					delivered := false
					g := gate{
						api:        remote{"https://remna.example.org/api", "fixture"},
						byUsername: path != byID,
						domains:    map[string]string{"shop.example.org": external},
						page: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
							delivered = true
							w.WriteHeader(200)
						}),
					}
					w := httptest.NewRecorder()
					g.ServeHTTP(w, httptest.NewRequest("GET", "https://shop.example.org/sample", nil))
					if delivered != (tc.want == 200) {
						t.Fatalf("unexpected Subscription Page forwarding: %v", delivered)
					}
					if w.Code != tc.want || w.Header().Get("Cache-Control") != "private, no-store" || tc.want == 503 && w.Body.Len() != 0 {
						t.Errorf("got %d, want %d with private response", w.Code, tc.want)
					}
				})
			}
		})
	}
}
