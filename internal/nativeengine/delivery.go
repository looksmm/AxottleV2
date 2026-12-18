package nativeengine

import (
	"context"
	"database/sql"
)

type publishedHost struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Port    string `json:"port"`
}

type deliverySnapshot struct {
	Active  bool            `json:"active"`
	Version int             `json:"version,omitempty"`
	Hosts   []publishedHost `json:"hosts"`
}

// Read a single consistent local publication. Never list a draft, transit
// account or raw Remnawave response, even for an operator with full access.
func publishedDelivery(ctx context.Context, db *sql.DB, project, id string) (deliverySnapshot, error) {
	out := deliverySnapshot{Hosts: []publishedHost{}}
	rows, err := db.QueryContext(ctx, `
 SELECT coalesce(b.active_version_id,'')<>'',coalesce(v.version_number,0),
 g.id IS NOT NULL,coalesce(g.metadata_json->>'name',''),coalesce(g.metadata_json->>'address',''),coalesce(g.metadata_json->>'port','')
 FROM connection_bundles b
 LEFT JOIN connection_bundle_versions v ON v.bundle_id=b.id AND v.id=b.active_version_id
 LEFT JOIN flow_generated_resources g ON g.bundle_id=b.id AND g.version_id=v.id
   AND g.external_system='remnawave' AND g.ownership='managed_by_flow_builder'
   AND g.resource_type='remnawave_host' AND g.metadata_json->>'role'='standard'
 WHERE b.project_id=$1 AND b.id=$2
 ORDER BY 4,5,6,g.id`, project, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var host publishedHost
		var present bool
		if err = rows.Scan(&out.Active, &out.Version, &present, &host.Name, &host.Address, &host.Port); err != nil {
			return out, err
		}
		found = true
		if present {
			out.Hosts = append(out.Hosts, host)
		}
	}
	if err = rows.Err(); err == nil && !found {
		err = sql.ErrNoRows
	}
	return out, err
}
