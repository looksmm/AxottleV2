package remnapage

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

const defaultID = "00000000-0000-0000-0000-000000000000"

func TestReadBack(t *testing.T) {
	cfg := Object{"version": "1", "custom": "before"}
	var writes int
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/subscription-page-configs", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(Object{"response": Object{"total": 1, "configs": []Page{{ID: defaultID, Name: "Default", Config: cfg}}}})
	})
	mux.HandleFunc("GET /api/subscription-page-configs/"+defaultID, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mock" {
			t.Error("wrong credential")
		}
		_ = json.NewEncoder(w).Encode(Object{"response": Page{ID: defaultID, Name: "Default", Config: cfg}})
	})
	mux.HandleFunc("PATCH /api/subscription-page-configs", func(w http.ResponseWriter, r *http.Request) {
		var in Object
		if json.NewDecoder(r.Body).Decode(&in) != nil || len(in) != 2 || in["uuid"] != defaultID {
			t.Error("unexpected payload")
		}
		writes++
		if writes == 1 {
			cfg = in["config"].(Object)
			w.WriteHeader(502)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := Client{Base: srv.URL + "/api/", Token: "mock"}
	pages, err := c.List(t.Context())
	if err != nil || len(pages) != 1 || pages[0].ID != defaultID || pages[0].Config != nil {
		t.Fatal(pages, err)
	}
	newCfg := Object{"version": "1", "custom": "after"}
	if _, err = c.Update(t.Context(), defaultID, "stale", newCfg); err != ErrConflict || writes != 0 {
		t.Fatal(err, writes)
	}
	if _, err = c.Update(t.Context(), defaultID, Hash(cfg), newCfg); err != nil || writes != 1 {
		t.Fatal(err, writes)
	}
	if _, err = c.Update(t.Context(), defaultID, Hash(newCfg), newCfg); err != nil || writes != 1 {
		t.Fatal(err, writes)
	}
	if _, err = c.Update(t.Context(), defaultID, Hash(newCfg), Object{"version": "2"}); err == nil || writes != 2 {
		t.Fatal(err, writes)
	}
	if _, err = c.Get(t.Context(), "../../users"); err != ErrInvalid {
		t.Fatal(err)
	}
}
func TestRedirect(t *testing.T) {
	redirected := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected = true }))
	defer other.Close()
	s := httptest.NewServer(http.RedirectHandler(other.URL, 302))
	defer s.Close()
	c := Client{Base: s.URL, Token: "mock"}
	if _, err := c.List(t.Context()); err == nil || redirected {
		t.Fatal("redirect followed")
	}
}
