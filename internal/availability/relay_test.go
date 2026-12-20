package availability

import (
	"context"
	"crypto/x509"
	"database/sql"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2/internal/healthpolicy"
)

func TestRelayEndpoint(t *testing.T) {
	n := Node{Target: Target{"1.1.1.1", "edge.example.org"}, Relay: &RelayCheck{Port: 8443, SNI: "example.com", Generation: 1}}
	addr, endpoint := n.frontEndpoint()
	if !n.Valid() || n.peerEligible() || n.Host != "edge.example.org" || addr != "1.1.1.1:8443" || endpoint.Host != "example.com" || endpoint.IP != n.IP {
		t.Fatal(n, addr, endpoint)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "example.com" || r.TLS.ServerName != "example.com" {
			t.Error("wrong HTTP or TLS name")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	c, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if got := exchange(ctx, c, endpoint, nil, Sample{}, roots); got.Code != "ok" || got.HTTP != 204 {
		t.Fatal(got)
	}
	n.Host = ""
	if !n.Valid() {
		t.Fatal("relay without optional domain")
	}
	n.Relay.Port = 22
	if n.Valid() {
		t.Fatal("low port allowed")
	}
	n.Relay.Port = 443
	n.IP = "127.0.0.1"
	if n.Valid() {
		t.Fatal("loopback allowed")
	}
	n.IP = "1.1.1.1"
	n.Host = "edge.example.org"
	n.Relay = &RelayCheck{}
	if n.Valid() || n.peerEligible() {
		t.Fatal("detached relay treated as a web server")
	}
	n.Relay = nil
	if addr, tgt := n.frontEndpoint(); !n.Valid() || !n.peerEligible() || addr != "1.1.1.1:443" || tgt != n.Target {
		t.Fatal("normal node changed")
	}
}

func TestRelayAvailabilityStore(t *testing.T) {
	url := os.Getenv("TEST_PATH_DATABASE_URL")
	if url == "" {
		t.Skip("isolated PostgreSQL required")
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(q string) {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(schema)
	exec(`INSERT INTO projects(id,name) VALUES ('relayproj','relay');
 INSERT INTO remnawave_connections(id,name,api_url,api_token_encrypted,project_id)
 VALUES ('c','test','https://panel.example.org','fixture','relayproj');
 INSERT INTO nodes(id,project_id,name,ip,domain,node_port,management_mode,status,node_type,runtime_mode,connection_id) VALUES
 ('edge','relayproj','Relay','1.1.1.1','edge.example.org',8443,'axottle_managed','active','relay','systemd_relay','c'),
 ('bridge','relayproj','Bridge','8.8.8.8','bridge.example.org',3000,'axottle_managed','active','worker','remnanode_docker','c');
 INSERT INTO core_tcp_relays(node_id,target_id,listen_ip,port,target_ip,server_name,max_connections,state)
 VALUES ('edge','bridge','1.1.1.1',8443,'8.8.8.8','bridge.example.org',256,'verified');
 INSERT INTO system_settings(key,value_json) VALUES ('availability.v1.edge','{"project":"relayproj","ip":"1.1.1.1","host":"edge.example.org","sources":{"core":{"code":"certificate","alarm":true}}}');`)
	ctx := t.Context()
	read := func() Node {
		list, err := Inventory(ctx, db, "relayproj")
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range list {
			if n.ID == "edge" {
				return n
			}
		}
		t.Fatal("missing relay")
		return Node{}
	}
	n := read()
	if !n.Valid() || n.peerEligible() || len(n.State.Sources) > 0 || n.Relay.SNI != "bridge.example.org" {
		t.Fatal(n)
	}
	pol, rev, err := healthpolicy.Load(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	pol.Front = true
	now := time.Now().Unix()
	n.State.add("core", Reading{At: now, Total: 1, OK: 1, Sample: Sample{Code: "ok"}}, pol)
	n.State.summarize(now, pol, nil)
	if !strings.Contains(n.State.Signal.Title, "8443") || !strings.Contains(n.State.Signal.Title, "bridge.example.org") {
		t.Fatal(n.State.Signal)
	}
	if err = save(ctx, db, n, nil, rev); err != nil {
		t.Fatal(err)
	}
	if read().State.Sources["core"].OK != 1 {
		t.Fatal("verified sample missing")
	}
	exec(`INSERT INTO axottle_path_history(project_id,node_id,source,ts,reading) VALUES
 ('relayproj','edge','other',extract(epoch from now())::bigint,'{"total":1,"ok":0}'),
 ('relayproj','edge','core',extract(epoch from now())::bigint,'{"total":1,"ok":1,"revision":"relay:1"}')`)
	if events, e := History(ctx, db, "relayproj", "edge"); e != nil || len(events) != 1 || events[0].Source != "core" {
		t.Fatal(events, e)
	}
	if days, e := Daily(ctx, db, "relayproj", "edge", 7); e != nil || len(days) != 1 || days[0].OK != 1 || days[0].Total != 1 {
		t.Fatal(days, e)
	}
	exec("UPDATE core_tcp_relays SET updated_at=updated_at+interval '1 second' WHERE node_id='edge'")
	if len(read().State.Sources) != 0 {
		t.Fatal("inherited stale outcome")
	}
	exec("DELETE FROM system_settings WHERE key='availability.v1.edge'")
	if err = save(ctx, db, n, nil, rev); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRow("SELECT count(*) FROM system_settings WHERE key='availability.v1.edge'").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	exec("UPDATE core_tcp_relays SET state='disabled' WHERE node_id='edge'")
	if reset := read(); reset.Valid() || reset.peerEligible() {
		t.Fatal("disabled relay probed")
	}
}
