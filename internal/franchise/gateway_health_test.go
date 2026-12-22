package franchise

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestGatewayPartnerOverlay(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	key := strings.Repeat("x", 64)
	t.Setenv("AXOTTLE_FRANCHISE_EDGE", put("edge.json", Encode(edgeSettings{IP: "192.0.2.1", Key: key})))
	t.Setenv("AXOTTLE_FRANCHISE_GATE", put("gate.json", Encode(obj{
		"Listen": "0.0.0.0:3011", "Container": true,
		"Backend": "https://remna.example.org", "Page": "http://page:3010", "Prefix": "sub",
		"StoreOrigin": "https://core.example.org", "SubscriptionPageToken": true,
		"TokenFile": put("page.token", []byte("fixture")), "Registry": put("routes.json", []byte("{}")),
	})))
	g, err := LoadGateway(os.Getenv("AXOTTLE_FRANCHISE_GATE"))
	if err != nil || g.listen != "0.0.0.0:3011" || !g.byUsername || g.api.base != "https://remna.example.org/api" {
		t.Fatal("gateway rejected partner-only inventory")
	}
	cfg, err := edgeConfig("/unused")
	if err != nil {
		t.Fatal(err)
	}
	g.edge = &edgeRegistry{store: g.store, key: cfg.Key}
	g.edge.transport = roundtrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://core.example.org/franchise-store/domains" || r.Method != "GET" ||
			r.Header.Get("X-Axottle-Edge") != key || r.Header.Get("Authorization") != "" {
			t.Fatal("wrong registry or credential")
		}
		w := httptest.NewRecorder()
		io.WriteString(w, "{}")
		return w.Result(), nil
	})
	g.edge.refresh(t.Context())
	req := httptest.NewRequest("GET", "http://"+gateHost+edgeHealthPath, nil)
	req.RemoteAddr = "127.0.0.1:8080"
	w := httptest.NewRecorder()
	g.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatal("empty authenticated registry was not ready")
	}
}

func TestGatewayEdgeHealth(t *testing.T) {
	empty := &edgeRegistry{at: time.Now(), table: map[string]edgeGrant{}}
	fresh := &edgeRegistry{at: time.Now(), table: map[string]edgeGrant{"partner.example.org": {Proof: "fixture"}}}
	stale := &edgeRegistry{at: time.Now().Add(-time.Minute), table: empty.table}
	const local = "127.0.0.1:8080"
	for _, tc := range []struct {
		registry           *edgeRegistry
		host, peer, method string
		want               int
	}{
		{nil, gateHost, local, "GET", 503},
		{&edgeRegistry{at: time.Now()}, gateHost, local, "GET", 503},
		{stale, gateHost, local, "GET", 503},
		{empty, gateHost, local, "GET", 204},
		{fresh, gateHost, "[::1]:8080", "GET", 204},
		{fresh, "partner.example.org", local, "GET", 404},
		{fresh, gateHost, "192.0.2.1:1234", "GET", 404},
		{fresh, gateHost, local, "POST", 404},
	} {
		req := httptest.NewRequest(tc.method, "http://"+tc.host+edgeHealthPath, nil)
		req.RemoteAddr = tc.peer
		w := httptest.NewRecorder()
		gate{edge: tc.registry}.ServeHTTP(w, req)
		if w.Code != tc.want || w.Header().Get("Cache-Control") != "private, no-store" || tc.want != 404 && w.Body.Len() != 0 {
			t.Errorf("%s %s from %s: got %d, want %d", tc.method, tc.host, tc.peer, w.Code, tc.want)
		}
		if tc.registry != nil && !tc.registry.attempt.IsZero() {
			t.Fatal("health check caused a registry request")
		}
	}
}

func TestGatewayEdgeRefreshValidation(t *testing.T) {
	body := ""
	transport := roundtrip(func(*http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		io.WriteString(w, body)
		return w.Result(), nil
	})
	g := &edgeRegistry{store: "https://core.example.org", key: strings.Repeat("x", 64), transport: transport}
	refresh := func(value string) {
		body = value
		g.attempt = time.Time{} // allow the next fixture without a one-second wait
		g.refresh(t.Context())
	}
	refresh(`{"error":{}}`)
	if g.table != nil || !g.at.IsZero() {
		t.Fatal("gateway became ready on an error document")
	}
	const host = "partner.example.org"
	cfg := edgeSettings{Key: g.key}
	live := edgeGrant{External: external, Expires: time.Now().Add(time.Hour).Unix(), Proof: cfg.proof("s", host, external), Live: true}
	pending := live
	pending.Live = false
	pending.Proof = cfg.proof("s2", "pending.example.org", external)
	pending.Expires = time.Now().Add(10 * time.Minute).Unix()
	expiring := live
	expiring.Expires = time.Now().Unix()
	expiring.Proof = cfg.proof("s3", "ending.example.org", external)
	// edgeList encodes these exact fields. A lease selected moments before
	// expiry may have elapsed by the time the gateway receives the response.
	refresh(string(Encode(map[string]edgeGrant{
		host: live, "pending.example.org": pending, "ending.example.org": expiring,
	})))
	if g.at.IsZero() || len(g.table) != 2 || g.table[host] != live || g.table["pending.example.org"] != pending {
		t.Fatal("valid live or pending grant lost, or expired grant retained")
	}
	at := g.at
	badProof := live
	badProof.Proof = strings.Repeat("z", 64)
	missingLive := obj{"External": external, "Proof": live.Proof, "Expires": live.Expires}
	for _, invalid := range []string{
		`null`, `{"error":{}}`, `{"partner.example.org":null}`, `{} {}`,
		string(Encode(obj{host: missingLive})),
		string(Encode(obj{host: badProof})),
		string(Encode(obj{host: live, "other.example.org": edgeGrant{}})),
		string(Encode(obj{"unknown": live})),
		string(Encode(obj{host: obj{"External": "bad", "Proof": live.Proof, "Expires": live.Expires, "Live": false}})),
		string(Encode(obj{host: obj{"External": external, "Proof": live.Proof, "Expires": 0, "Live": false}})),
		"{}" + strings.Repeat(" ", 4<<20),
	} {
		refresh(invalid)
		if !g.at.Equal(at) || len(g.table) != 2 || g.table[host] != live {
			t.Fatal("invalid response replaced trusted data or extended freshness")
		}
	}
	refresh(`{}`)
	if g.table == nil || len(g.table) != 0 {
		t.Fatal("empty registry must clear old permissions")
	}
}

func TestGatewayEdgeRefreshOverlap(t *testing.T) {
	g := &edgeRegistry{store: "https://core.example.org", key: strings.Repeat("x", 64)}
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	first := true
	g.transport = roundtrip(func(*http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if first {
			first = false
			close(started)
			<-release
			w.Write(Encode(map[string]edgeGrant{"partner.example.org": {
				External: external, Expires: time.Now().Add(time.Hour).Unix(), Live: true,
				Proof: strings.Repeat("a", 64),
			}}))
		} else {
			io.WriteString(w, "{}")
		}
		return w.Result(), nil
	})
	go func() {
		defer close(done)
		g.refresh(t.Context())
	}()
	<-started
	g.mu.Lock()
	g.attempt = time.Time{}
	g.mu.Unlock()
	g.refresh(t.Context())
	at := g.at
	close(release)
	<-done
	if at.IsZero() || !g.at.Equal(at) || g.table == nil || len(g.table) != 0 {
		t.Fatal("a delayed response restored a revoked domain")
	}
}

func TestGatewayRegistryRecoversAfterStalledConnection(t *testing.T) {
	var count atomic.Int32
	var connections atomic.Int32
	stalled := make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != edgePath || r.Header.Get("X-Axottle-Edge") != "fixture" {
			t.Error("wrong registry request")
			w.WriteHeader(403)
			return
		}
		switch count.Add(1) {
		case 1:
			w.Write(Encode(map[string]edgeGrant{"partner.example.org": {External: external, Proof: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix(), Live: true}}))
		case 2:
			close(stalled)
			<-r.Context().Done()
		default:
			io.WriteString(w, "{}")
		}
	}))
	srv.EnableHTTP2 = true
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	srv.StartTLS()
	defer srv.Close()
	tr := edgeTransport()
	tr.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	g := &edgeRegistry{store: srv.URL, key: "fixture", transport: tr}
	g.refresh(t.Context())
	if !g.table["partner.example.org"].Live {
		t.Fatal("initial registry missing")
	}
	at := g.at
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	g.attempt = time.Time{}
	go func() { defer close(done); g.refresh(ctx) }()
	select {
	case <-stalled:
	case <-time.After(5 * time.Second):
		t.Fatal("second request not received")
	}
	cancel()
	<-done
	if !g.at.Equal(at) || !g.table["partner.example.org"].Live {
		t.Fatal("canceled refresh changed registry")
	}
	g.attempt = time.Time{}
	g.refresh(t.Context())
	if !g.at.After(at) || len(g.table) != 0 || connections.Load() != 3 {
		t.Fatalf("expected a fresh connection per poll and removal of revoked grant, connections=%d", connections.Load())
	}
}

// Model an installed gateway with a page-scoped token. A healthy registry
// alone doesn't exercise Remnawave, the theme, or the cabinet.
func TestGatewayRecoversSubscriptionAfterThemeFailure(t *testing.T) {
	const host = "shop.example.org"
	var requests, connections, themes, checkouts atomic.Int32
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.ProtoMajor != 1 || !r.Close {
			t.Errorf("reusable connection for %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/api/sub/sample/info":
			io.WriteString(w, `{"response":{"isFound":true,"user":{"username":"observer","shortUuid":"sample"}}}`)
		case "/api/users/by-username/observer":
			w.Write(Encode(obj{"response": account{ID: 1, Username: "observer", ShortUUID: "sample", ExternalSquadUUID: external}}))
		case "/franchise-store/theme":
			switch themes.Add(1) {
			case 1:
				w.WriteHeader(http.StatusServiceUnavailable)
			case 2:
				panic(http.ErrAbortHandler) // lose the connection before headers
			default:
				w.Write(Encode(site{Name: "Test", Theme: "orbit", Cabinet: true}))
			}
		case "/franchise-store/account":
			if r.Header.Get("X-Key-Proof") == "" {
				t.Error("missing subscription proof")
			}
			io.WriteString(w, "cabinet")
		case "/sample":
			io.WriteString(w, "profile")
		case "/franchise-store/shop":
			checkouts.Add(1)
			panic(http.ErrAbortHandler)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	upstream.EnableHTTP2 = true
	upstream.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	upstream.StartTLS()
	defer upstream.Close()
	dir := t.TempDir()
	token, config := filepath.Join(dir, "page.token"), filepath.Join(dir, "gate.json")
	if err := os.WriteFile(token, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, Encode(obj{
		"Listen": "127.0.0.1:3011", "SubscriptionPageToken": true, "TokenFile": token,
		"Backend": upstream.URL, "StoreOrigin": upstream.URL, "Page": upstream.URL,
		"Domains": map[string]string{host: external},
	}), 0600); err != nil {
		t.Fatal(err)
	}
	g, err := LoadGateway(config)
	if err != nil {
		t.Fatal(err)
	}
	g.transport.(*http.Transport).TLSClientConfig = upstream.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	for _, tc := range []struct {
		path, agent string
		status      int
		body        string
	}{
		{"/", "Mozilla", 503, ""},
		{"/sample", "Mozilla", 503, ""},
		{"/sample", "Mozilla", 200, "cabinet"},
		{"/sample", "Happ", 200, "profile"},
	} {
		r := httptest.NewRequest("GET", "https://"+host+tc.path, nil)
		r.Header.Set("User-Agent", tc.agent)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != tc.status || tc.status == 200 && w.Body.String() != tc.body || tc.status == 503 && w.Header().Get("Retry-After") == "" {
			t.Fatalf("%s %s: got %d %q", tc.agent, tc.path, w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest("POST", "https://"+host+"/shop", strings.NewReader("action=invoice"))
	r.Header.Set("Origin", "https://"+host)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	if w.Code != 503 || checkouts.Load() != 1 || themes.Load() != 3 || requests.Load() != connections.Load() {
		t.Fatalf("checkout status %d, checkouts %d, themes %d, requests %d, connections %d",
			w.Code, checkouts.Load(), themes.Load(), requests.Load(), connections.Load())
	}
}
