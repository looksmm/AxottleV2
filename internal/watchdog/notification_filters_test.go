package watchdog

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2-sdk/healthpolicy"
)

func openWatchFixture(t *testing.T) *sql.DB {
	t.Helper()
	url := os.Getenv("TEST_NOTIFICATION_WATCH_URL")
	if url == "" {
		t.Skip("requires disposable Watch database")
	}
	cfg, err := pgx.ParseConfig(url)
	if err != nil || !strings.HasPrefix(cfg.Database, "axottle_watch_test_") {
		t.Fatal("expected disposable Watch database")
	}
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { db.Close() })
	return db
}

func TestNotificationFilterViews(t *testing.T) {
	db := openWatchFixture(t)
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(q string) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	install := func(name string) { exec(watchFixtureSQL(t, name, "proj")) }
	exec("CREATE SCHEMA axottle_watch")
	install("install")
	install("availability")
	install("probes")
	exec(`INSERT INTO projects(id,name) VALUES ('proj','One'),('second','Two');
 INSERT INTO nodes(id,project_id,name,ip,management_mode,status) VALUES
 ('node','proj','Target','192.0.2.1','axottle_managed','active'),
 ('peer','proj','Peer','192.0.2.2','axottle_managed','active'),
 ('other','second','Other','192.0.2.3','axottle_managed','active');
 INSERT INTO system_settings(key,value_json) VALUES
 ('availability.v1.node',jsonb_build_object('project','proj','ip','192.0.2.1','host','','signal','{"status":"incident","title":"both"}'::jsonb,
 'sources',jsonb_build_object('core',jsonb_build_object('ok',0,'total',1,'alarm',true,'at',extract(epoch from now())::bigint),
 'peer',jsonb_build_object('ok',0,'total',1,'alarm',true,'at',extract(epoch from now())::bigint)))),
 ('notification_mutes.v1.node','{"project":"proj","node_id":"node","rules":[
 {"source":"core","expires_at":null,"reason":"internal only","author":"owner"},
 {"source":"peer:peer","expires_at":"2000-01-01T00:00:00Z"},
 {"source":"iwtsy","port":443,"site_id":"east","expires_at":"2100-01-01T00:00:00Z"}]}');
 INSERT INTO external_probe_providers(id,type,name,metadata_json)
 VALUES ('probe-v1-iwtsy-test','iwtsy','IWTSY',jsonb_build_object('project','proj',
 'policy','{"enabled":true,"consent":true,"telegram":true,"interval":60,"targets":[{"node_id":"node","address":"192.0.2.1","port":443}]}'::jsonb,
 'readings',jsonb_build_object('node:443',jsonb_build_object('status','unreachable','ok',0,'total',2,'alert',true,'failures',1,'complete',true,
 'fresh',extract(epoch from now())::bigint,'at',extract(epoch from now())::bigint,
 'sites','[{"id":"east","name":"East","ok":false},{"id":"west","name":"West","ok":false}]'::jsonb))))`)
	s := State{}
	// Older Core sets alert=true on the first IWTSY failure. Multiple Watch
	// ticks reading that same measurement must not generate a message.
	for range 2 {
		if events, ready := s.probeNotices(ctx, tx); !ready || len(events) != 0 {
			t.Fatalf("premature notification: %+v", events)
		}
	}
	exec(`UPDATE external_probe_providers SET metadata_json=jsonb_set(metadata_json,'{readings,node:443,failures}','2'::jsonb) WHERE id='probe-v1-iwtsy-test'`)
	check := func(detailed bool, active bool) {
		t.Helper()
		paths, ready, err := loadAvailability(ctx, tx)
		if err != nil || ready != detailed || len(paths) != 1 {
			t.Fatalf("expected detailed=%t, got %t %#v %v", detailed, ready, paths, err)
		}
		var report Snapshot
		events := s.pathNotices(time.Now(), node{ID: "node", Name: "Target"}, paths["node"], healthpolicy.Default(), &report, map[string]string{"peer": "Peer"})
		if report.Health != "degraded" || len(report.Incidents) != 1 || !strings.Contains(report.Incidents[0].Title, "both") {
			t.Fatal(report)
		}
		if !detailed {
			if len(events) != 1 || !strings.Contains(events[0].text, "both") {
				t.Fatal(events)
			}
		} else if active {
			if len(events) != 1 || !strings.Contains(events[0].text, "Peer") {
				t.Fatal(events)
			}
		} else if len(events) != 2 {
			t.Fatal(events)
		}
		events, ready = s.probeNotices(ctx, tx)
		if !ready || s.probeFilters != detailed || len(events) != 1 || events[0].iwtsy == nil {
			t.Fatalf("probes: %t %t %+v", ready, s.probeFilters, events)
		}
		if active {
			if events[0].iwtsy.total != 1 || !strings.Contains(events[0].text, "West") || strings.Contains(events[0].text, "East") {
				t.Fatal(events)
			}
		} else if events[0].iwtsy.total != 2 {
			t.Fatal(events)
		}
	}
	check(false, false)
	install("notification_filters")
	install("notification_filters")
	check(true, true)
	var raw string
	if err := tx.QueryRowContext(ctx, "SELECT to_jsonb(v)::text FROM axottle_watch.notification_sources v").Scan(&raw); err != nil || strings.Contains(raw, "internal only") || strings.Contains(raw, "owner") {
		t.Fatal("view leakage", err)
	}
	exec(`UPDATE system_settings SET value_json=jsonb_set(value_json,'{rules,0,expires_at}',to_jsonb(now())) WHERE key='notification_mutes.v1.node';
 UPDATE system_settings SET value_json=jsonb_set(value_json,'{rules,2,expires_at}',to_jsonb(now())) WHERE key='notification_mutes.v1.node';`)
	check(true, false)
	exec(`UPDATE system_settings SET value_json='{"project":"second","node_id":"node","rules":[{"source":"core","expires_at":null},{"source":"iwtsy","port":443,"expires_at":null}]}' WHERE key='notification_mutes.v1.node'`)
	check(true, false)
	// Both deployed SQL adapters pass the entire signal through. Even when
	// Core is also failing, a statistics-only peer must never get a notice.
	exec(`UPDATE system_settings SET value_json=jsonb_set(value_json,'{signal,statistics}',
 '{"sources":["peer"],"ok":0,"total":1}'::jsonb) WHERE key='availability.v1.node'`)
	paths, detailed, err := loadAvailability(ctx, tx)
	if err != nil || !detailed || !paths["node"].signal.StatisticsOnly("peer") {
		t.Fatal("missing peer policy in Watch", err)
	}
	var report Snapshot
	events := s.pathNotices(time.Now(), node{ID: "node", Name: "Target"}, paths["node"], healthpolicy.Default(), &report, map[string]string{"peer": "Peer"})
	if len(events) != 1 || !strings.Contains(events[0].text, "HTTPS с панели") || report.Health != "degraded" {
		t.Fatal("wrong alerts for mixed observations", events, report)
	}
	exec(`DROP VIEW axottle_watch.notification_sources;
 CREATE VIEW axottle_watch.notification_sources AS SELECT 'bad' AS id;
 DROP VIEW axottle_watch.notification_probes;`)
	check(false, false)
}

// The integration database role owns the schema, no global roles are needed.
func watchFixtureSQL(t *testing.T, name, project string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("../../packaging/watchdog", name+".sql"))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(string(b), "\n") {
		if line == "BEGIN;" || line == "COMMIT;" || strings.HasPrefix(line, "\\") || strings.HasPrefix(line, "GRANT ") {
			continue
		}
		lines = append(lines, strings.ReplaceAll(line, ":'project_id'", "'"+project+"'"))
	}
	return strings.Join(lines, "\n")
}
