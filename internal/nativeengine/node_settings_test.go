package nativeengine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNodeSettingsPostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	for _, table := range strings.Fields("node_group_members node_config_contributions connection_bundles remnawave_nodes_snapshot remnawave_connections") {
		f.exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	f.exec(`UPDATE nodes SET name='Amsterdam',country_code='NE',country_name='Niger',location_json='{"country":"NE","country_flag":"🇳🇪","country_name":"Niger","asn":"AS10"}' WHERE id='n'`)
	var card struct {
		Updated string `json:"updated_at"`
	}
	if json.Unmarshal([]byte(f.panel("GET", "/n", "", 200)), &card) != nil || card.Updated == "" {
		t.Fatal("missing node version")
	}
	f.panel("PATCH", "/n", `{"expected_updated_at":null}`, 400)
	f.panel("PATCH", "/n", `{"country_code":"123"}`, 400)
	patch := fmt.Sprintf(`{"expected_updated_at":%q,"display_name":"North","city":"Amsterdam","country_code":"nl","notes":"new"}`, card.Updated)
	f.panel("PATCH", "/n", patch, 200)
	f.panel("PATCH", "/n", strings.Replace(patch, "new", "old", 1), 409)
	f.check(`SELECT notes='new' AND country_code='NL' AND country_name='Netherlands' AND location_json @> '{"country":"NL","country_code":"NL","country_name":"Netherlands","country_flag":"🇳🇱","asn":"AS10","city":"Amsterdam"}' FROM nodes WHERE id='n'`)
	raw := f.panel("PATCH", "/n", `{"location":{"country_code":""}}`, 200)
	if !strings.Contains(raw, `"country_code":"NL"`) {
		t.Fatal("auto country was not detected")
	}
	f.check(`SELECT country_code='' AND country_name='' AND NOT location_json ?| ARRAY['country','country_flag','country_code','country_name'] AND location_json->>'asn'='AS10' FROM nodes WHERE id='n'`)
	f.panel("PATCH", "/n", `{"country_code":"NE"}`, 200)
	f.panel("PATCH", "/n", `{"notes":"independent edit"}`, 200)
	f.check(`SELECT country_code='NE' AND country_name='Niger' AND notes='independent edit'
        AND location_json->>'asn'='AS10' AND location_json->>'country_flag'='🇳🇪' FROM nodes WHERE id='n'`)
}

type geoRoundTrip func(*http.Request) (*http.Response, error)

func (run geoRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return run(r) }

func TestNodeGeoAsyncPostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	const ip = "192.0.2.177"
	f.exec(`UPDATE nodes SET ip='192.0.2.177',country_code='',city='Utrecht',location_json='{"city":"Utrecht"}' WHERE id='n'`)
	defer func() {
		geoIPMu.Lock()
		delete(geoIPCache, ip)
		geoIPMu.Unlock()
	}()
	var count atomic.Int32
	var callers sync.WaitGroup
	reply := make(chan struct{})
	client := &http.Client{Transport: geoRoundTrip(func(r *http.Request) (*http.Response, error) {
		count.Add(1)
		<-reply
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"success":true,"country_code":"NL","country":"Netherlands","city":"Amsterdam"}`))}, nil
	})}
	for range 20 {
		callers.Go(func() { f.backfillNodeGeoAsync("n", ip, client) })
	}
	callers.Wait()
	close(reply)
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var ready bool
		if err := f.db.QueryRow(`SELECT country_code='NL' AND city='Utrecht' AND location_json->>'city'='Utrecht' FROM nodes WHERE id='n'`).Scan(&ready); err != nil {
			t.Fatal(err)
		}
		if ready && count.Load() == 1 {
			return
		}
	}
	t.Fatalf("geolocation missing or duplicated, requests %d", count.Load())
}
