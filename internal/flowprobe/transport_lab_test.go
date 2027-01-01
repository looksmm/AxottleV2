package flowprobe

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2/internal/xraycfg"
	"github.com/looksmm/AxottleV2/internal/xraytest"
)

// Every address used by the lab is numeric loopback. The name is only the
// identity on httptest's certificate. A default blackhole restricts both ends.
const labIP = "127.0.0.1"
const labName = "example.com"

type labMap = map[string]any

func labAddr(port int) string { return net.JoinHostPort(labIP, strconv.Itoa(port)) }
func labCheck(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func labJSON(t testing.TB, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	labCheck(t, err)
	return b
}
func labPort(t testing.TB) (int, net.Listener) {
	t.Helper()
	l, err := net.Listen("tcp4", labIP+":0")
	labCheck(t, err)
	t.Cleanup(func() { l.Close() })
	return l.Addr().(*net.TCPAddr).Port, l
}

type labCase struct{ network, security, mode, flow string }
type labPair struct {
	xray, site *xraytest.Link
	client     *http.Client
	udpIn      int
	udpSink    *net.UDPConn
}

func labServerStream(t testing.TB, c labCase, origin *httptest.Server, site int) (labMap, []string) {
	stream := labMap{"security": c.security, "network": c.network}
	var cert []string
	if c.security == "reality" {
		key, err := ecdh.X25519().GenerateKey(rand.Reader)
		labCheck(t, err)
		short := make([]byte, 4)
		rand.Read(short)
		stream["realitySettings"] = labMap{"privateKey": base64.RawURLEncoding.EncodeToString(key.Bytes()), "serverNames": []string{labName}, "shortIds": []string{hex.EncodeToString(short)}, "target": labAddr(site)}
	} else {
		pair := origin.TLS.Certificates[0]
		der, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
		labCheck(t, err)
		encode := func(kind string, raw []byte) []string {
			return strings.Split(strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: raw}))), "\n")
		}
		cert = encode("CERTIFICATE", pair.Certificate[0])
		stream["tlsSettings"] = labMap{"serverName": labName, "alpn": []string{"h2", "http/1.1"}, "certificates": []labMap{{"certificate": cert, "key": encode("PRIVATE KEY", der)}}}
	}
	if c.network == "xhttp" {
		stream["xhttpSettings"] = labMap{"path": "/lab/check", "host": labName, "mode": c.mode}
	}
	if c.network == "grpc" {
		stream["grpcSettings"] = labMap{"serviceName": "LocalLab", "authority": labName}
	}
	if c.network == "ws" {
		stream["wsSettings"] = labMap{"path": "/lab/check", "host": labName}
		stream["tlsSettings"].(labMap)["alpn"] = []string{"http/1.1"}
	}
	return stream, cert
}

func startLab(t *testing.T, c labCase, origin, app *httptest.Server) *labPair {
	t.Helper()
	bin := xraytest.Binary(t)
	xport, xhold := labPort(t)
	socks, shold := labPort(t)
	pair := &labPair{xray: xraytest.NewLink(t, xport), site: xraytest.NewLink(t, origin.Listener.Addr().(*net.TCPAddr).Port)}
	server, cert := labServerStream(t, c, origin, pair.site.Port())
	user := make([]byte, 16)
	rand.Read(user)
	id := fmt.Sprintf("%x-%x-%x-%x-%x", user[:4], user[4:6], user[6:8], user[8:10], user[10:])
	const binding = "12345678-4321-1234-abcd-0123456789ab"
	in := labMap{"tag": "server", "protocol": "vless", "listen": labIP, "port": pair.xray.Port(),
		"settings": labMap{"decryption": "none", "clients": []labMap{{"id": id, "flow": c.flow}}}, "streamSettings": server}
	p := profile{UUID: binding, Inbounds: []ref{{UUID: binding, Tag: "server"}}}
	labCheck(t, json.Unmarshal(labJSON(t, labMap{"inbounds": []labMap{in}}), &p.Config))
	p.Config.Inbounds[0].Settings.Flow = &c.flow
	h := host{Address: labName, SNI: labName, Port: pair.xray.Port(), SecurityLayer: "DEFAULT"}
	h.Inbound.ConfigProfileUUID, h.Inbound.ConfigProfileInboundUUID = binding, binding
	if c.network == "ws" {
		h.Path, h.Host, h.Fingerprint = "/lab/check", labName, "chrome"
		h.ALPN = json.RawMessage(`"http/1.1"`)
	}
	if c.network == "xhttp" {
		h.Path, h.Host = "/lab/check", labName
		h.XHTTPExtra = json.RawMessage(`{"xmux":{"hKeepAlivePeriod":30,"hMaxReusableSecs":"180-300"}}`)
	}
	cat := catalog{user: id, allowed: map[string]bool{binding: true}, profiles: map[string]profile{binding: p}}
	r := cat.dial(t.Context(), h, "synthetic")
	if r.problem != "" {
		t.Fatal("lab route", r.problem)
	}
	if c.security == "tls" {
		// Pin the local CA. Do not disable certificate verification.
		tls := r.outbound["streamSettings"].(labMap)["tlsSettings"].(labMap)
		tls["disableSystemRoot"] = true
		tls["certificates"] = []labMap{{"usage": "verify", "certificate": cert}}
	}
	pass := rand.Text()
	body, err := xrayConfig(r, labIP, socks, pass)
	labCheck(t, err)
	var config labMap
	labCheck(t, json.Unmarshal(body, &config))
	client := config["outbounds"].([]any)[0].(labMap)
	client["tag"] = "client"
	auth := config["inbounds"].([]any)[0].(labMap)
	auth["tag"] = "tap"
	in["port"] = xport
	sink, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(labIP)})
	labCheck(t, err)
	pair.udpSink = sink
	t.Cleanup(func() { sink.Close() })
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(labIP)})
	labCheck(t, err)
	pair.udpIn = udp.LocalAddr().(*net.UDPAddr).Port
	udp.Close()
	udpTap := labMap{"tag": "udp", "protocol": "dokodemo-door", "listen": labIP, "port": pair.udpIn, "settings": labMap{"address": labIP, "port": 443, "network": "udp"}}
	config["inbounds"] = []labMap{auth, udpTap, in}
	// Recent cores protect private destinations on server-side freedom
	// outbounds. Permit only these test sockets, never a subnet or a device.
	endpoint := app.Listener.Addr().(*net.TCPAddr).Port
	testOnly := func(network string, port int) []labMap {
		return []labMap{
			{"action": "allow", "ip": []string{labIP + "/32"}, "port": port, "network": network},
			{"action": "block", "network": "tcp,udp"},
		}
	}
	// The July and November builds use finalRules for the same constraint.
	tcpRules, udpRules := testOnly("tcp", endpoint), testOnly("udp", sink.LocalAddr().(*net.UDPAddr).Port)
	config["outbounds"] = []labMap{{"tag": "stop", "protocol": "blackhole"}, client,
		{"tag": "endpoint", "protocol": "freedom", "settings": labMap{"firewall": tcpRules, "finalRules": tcpRules}},
		{"tag": "udp-test", "protocol": "freedom", "settings": labMap{"redirect": sink.LocalAddr().String(), "firewall": udpRules, "finalRules": udpRules}}}
	config["routing"] = labMap{"rules": []labMap{
		{"type": "field", "inboundTag": []string{"tap", "udp"}, "outboundTag": "client"},
		{"type": "field", "inboundTag": []string{"server"}, "network": "tcp", "ip": []string{labIP + "/32"}, "port": endpoint, "outboundTag": "endpoint"},
		{"type": "field", "inboundTag": []string{"server"}, "network": "udp", "ip": []string{labIP + "/32"}, "port": 443, "outboundTag": "udp-test"},
	}}
	raw := labJSON(t, config)
	xraytest.Check(t, raw)
	work := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Minute)
	cmd := xraytest.Command(ctx, bin, work, raw)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	xhold.Close()
	shold.Close()
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(4 * time.Second)
	// Both ends are in one process. Its SOCKS listener can come up before
	// the VLESS listener. Establish readiness without using the measured
	// link, retrying an application request or warming an XHTTP channel.
	for _, port := range []int{xport, socks} {
		for {
			l, err := net.DialTimeout("tcp4", labAddr(port), 100*time.Millisecond)
			if err == nil {
				l.Close()
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("local Xray did not open port %d", port)
			}
			select {
			case <-done:
				t.Fatalf("Xray stopped: %.512s", output.String())
			case <-time.After(15 * time.Millisecond):
			}
		}
	}
	tr := app.Client().Transport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(&url.URL{Scheme: "socks5h", Host: labAddr(socks), User: url.UserPassword("probe", pass)})
	tr.DisableKeepAlives = true
	t.Cleanup(tr.CloseIdleConnections)
	pair.client = &http.Client{Transport: tr, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return pair
}

func rawLab(security string) labCase {
	return labCase{network: "raw", security: security, flow: xraycfg.Vision}
}
