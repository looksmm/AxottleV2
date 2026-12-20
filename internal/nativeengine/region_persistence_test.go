package nativeengine

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"golang.org/x/crypto/bcrypt"
)

func TestTableInitializationRetryAndLateRegionTimeout(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin := stdlib.OpenDB(*cfg)
	defer admin.Close()
	schema := fmt.Sprintf("region_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec("DROP SCHEMA " + schema + " CASCADE")
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	api := NewAPIPlane(db, nil)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, ensure := range []func(context.Context) error{api.ensureRegionTable, api.ensureConfiguratorTable} {
		if err := ensure(canceled); err == nil {
			t.Fatal("canceled initialization succeeded")
		}
		if err := ensure(t.Context()); err != nil {
			t.Fatal("initialization did not recover", err)
		}
	}
	if _, err := db.Exec("CREATE TABLE nodes(id text,project_id text,status text,management_mode text);INSERT INTO nodes VALUES ('node','project','active','axottle_managed'); CREATE TABLE agents(id text,node_id text,status text);INSERT INTO agents VALUES ('agent','node','online')"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	older := now.Add(-3 * time.Minute)
	api.persistRegionJobState("node", "agent", "project", "first", "pending", nil, &older, nil)
	api.persistRegionJobState("node", "agent", "project", "second", "pending", nil, &now, nil)
	api.persistRegionJobState("node", "agent", "project", "first", "timeout", nil, &older, nil)
	restored := NewAPIPlane(db, nil).loadNodeRegionCheck(t.Context(), "node", "project")
	if restored.ID != "second" || restored.State != "pending" {
		t.Fatalf("restored job: %+v", restored)
	}
}

func TestAgentlessRegionChecks(t *testing.T) {
	db, exec := abuseTestDB(t)
	const token = "testprefix12-fixture"
	hash, err := bcrypt.GenerateFromPassword([]byte(token), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE agents SET auth_token_hash=$1,auth_token_prefix='testprefix12' WHERE id='a'", string(hash)); err != nil {
		t.Fatal(err)
	}
	api := NewAPIPlane(db, nil)
	start := func(project, want string) RegionCheckJob {
		t.Helper()
		j, err := api.startNodeRegionCheck(t.Context(), "n", project)
		if err != nil || j.State != want {
			t.Fatal(j, err)
		}
		return j
	}
	start("other", "no_agent")
	j := start("p", "pending")
	request := func(method string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, "/agent-policy/v1/region/a", strings.NewReader(`{"id":"`+j.ID+`","rows":[{"mode":"direct"},{"mode":"warp"},{"mode":"psiphon"}]}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		if !api.HandleRegionAgent(w, r) || w.Code != want {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body)
		}
	}
	request("GET", 200)
	exec("UPDATE nodes SET project_id='other' WHERE id='n'")
	request("GET", 401)
	exec("UPDATE nodes SET project_id='p',management_mode='agentless' WHERE id='n'")
	start("p", "no_agent")
	request("GET", 401)
	request("POST", 401)
	var state string
	if err := db.QueryRow("SELECT state FROM node_egress_region_checks WHERE node_id='n'").Scan(&state); err != nil || state != "pending" {
		t.Fatal(state, err)
	}
}
