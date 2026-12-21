package nativeengine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
)

func TestFranchiseInitRetryPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	exec("CREATE TABLE secrets (LIKE public.secrets INCLUDING ALL)")
	vault, err := secretstore.New(db, randomHex(24))
	if err != nil {
		t.Fatal(err)
	}
	a := NewAPIPlane(db, nil)
	a.Secrets = vault
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	// No projects table in this private schema yet. The initial migration
	// must roll back and the store must stay closed while it is incomplete.
	a.StartFranchises(ctx)
	check := func(status int) {
		t.Helper()
		w := httptest.NewRecorder()
		a.FranchiseStore(w, httptest.NewRequest(http.MethodGet, "/franchise-store/account", nil))
		if w.Code != status {
			t.Fatalf("unexpected store status %d, want %d", w.Code, status)
		}
		if status == http.StatusServiceUnavailable && w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("startup failure must not be cached")
		}
	}
	check(http.StatusServiceUnavailable)
	exec("CREATE TABLE projects (LIKE public.projects INCLUDING ALL)")
	for a.FranchisesUnavailable() {
		select {
		case <-ctx.Done():
			t.Fatal("automatic start did not recover")
		case <-time.After(20 * time.Millisecond):
		}
	}
	// Normal routing rejects the absent subscription host after startup.
	check(http.StatusNotFound)
	var count int
	if err := db.QueryRow("SELECT count(*) FROM franchise_sessions").Scan(&count); err != nil || count != 0 {
		t.Fatalf("session schema unavailable after recovery: %v", err)
	}
}
