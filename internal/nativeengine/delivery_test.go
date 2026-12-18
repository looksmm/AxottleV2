package nativeengine

import (
	"database/sql"
	"errors"
	"testing"
)

func TestPublishedDeliveryPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	exec(`CREATE TABLE connection_bundles (LIKE public.connection_bundles INCLUDING ALL);
 CREATE TABLE connection_bundle_versions (LIKE public.connection_bundle_versions INCLUDING ALL);
 CREATE TABLE flow_generated_resources (LIKE public.flow_generated_resources INCLUDING ALL);
 INSERT INTO connection_bundles(id,project_id,name,active_version_id,draft_version_id)VALUES('flow','p','Flow','v','draft'),('empty','p','Empty',NULL,'d');
 INSERT INTO connection_bundle_versions(id,bundle_id,version_number,version_type)VALUES('v','flow',4,'active'),('draft','flow',5,'draft');
 INSERT INTO flow_generated_resources(id,bundle_id,version_id,resource_type,resource_id,metadata_json)VALUES
 ('r','flow','v','remnawave_host','h','{"name":"Public","role":"standard","address":"site.example","port":443}'),
 ('r2','flow','draft','remnawave_host','h2','{"role":"standard","address":"draft.example"}'),
 ('r3','flow','v','remnawave_host','h3','{"role":"transit","address":"transit.example"}'),
 ('r4','flow','v','remnawave_node','h4','{"role":"standard","address":"private.example"}');`)
	got, err := publishedDelivery(t.Context(), db, "p", "flow")
	if err != nil || !got.Active || got.Version != 4 || len(got.Hosts) != 1 || got.Hosts[0] != (publishedHost{"Public", "site.example", "443"}) {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err = publishedDelivery(t.Context(), db, "other", "flow"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	empty, err := publishedDelivery(t.Context(), db, "p", "empty")
	if err != nil || empty.Active || empty.Hosts == nil || len(empty.Hosts) != 0 {
		t.Fatal(empty, err)
	}
}

func TestPrivateSearchSelectionPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	exec(`CREATE TABLE search_hits (LIKE public.search_hits INCLUDING ALL);
 INSERT INTO nodes(id,project_id,name,ip,status,management_mode)VALUES('notmine','other','Node','192.0.2.2','active','axottle_managed')`)
	op := &Operator{ID: "viewer", Permissions: []string{"nodes.view"}, ProjectIDs: []string{"p"}}
	for _, v := range []struct {
		project, kind, id string
		want              bool
	}{
		{"p", "node", "n", true}, {"p", "node", "n", true}, {"p", "unit", "n", false}, {"p", "node", "notmine", false}, {"other", "node", "notmine", false},
	} {
		if got, err := recordSelection(t.Context(), db, op, v.project, v.kind, v.id); err != nil || got != v.want {
			t.Fatal(v, got, err)
		}
	}
	var n int
	if err := db.QueryRow("SELECT sum(hits) FROM search_hits WHERE prefix='' AND admin_id='viewer'").Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}

func TestBackupHistoryIsGlobal(t *testing.T) {
	viewer := &Operator{Permissions: []string{"backups.view"}, ProjectIDs: []string{"p"}}
	if backupReader(viewer) || backupReader(&Operator{GlobalProjects: true}) {
		t.Fatal("unscoped history accessible")
	}
	viewer.GlobalProjects = true
	if !backupReader(viewer) || !backupReader(&Operator{IsBootstrapSuperuser: true, Permissions: []string{"*"}}) || backupReader(&Operator{IsBootstrapSuperuser: true}) {
		t.Fatal("global history reader refused")
	}
}
