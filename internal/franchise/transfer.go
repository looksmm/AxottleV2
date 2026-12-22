package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/subpool"
)

// A pending destination never replaces the Engine assignment. It authorizes
// only the gateway challenge, and only after a fresh TXT check. The original
// route and lease remain usable until the new gateway proves the same squad.
type Transfer struct {
	Target    subpool.Entry `json:"target"`
	Service   string        `json:"service"`
	Squad     string        `json:"squad"`
	Published int64         `json:"published"`
	Until     int64         `json:"until"`
}

const transferPrefix = "delivery.transfer.v1."

func TransferKey(host string) string { return transferPrefix + host }

// The zone manager retains ownership of its records. A managed name may
// use the SUB gateway only for the exact project and connection of its zone.
func CanRouteHost(project, connection, host string) bool {
	if ValidatePartnerHost(host) == nil {
		return true
	}
	zs, err := zonesFor(project, []string{host})
	return err == nil && len(zs) == 1 && zs[0].Connection == connection && zs[0].Control != host &&
		len(host) <= 244 && domainRE.MatchString(host)
}

func (v Transfer) Valid() bool {
	e := v.Target
	return idRE.MatchString(v.Service) && uuidRE.MatchString(v.Squad) && v.Published > 0 &&
		CanRouteHost(e.Project, e.Connection, e.Domain)
}

// Reuse the same checks for the pool, the agent job and every challenge.
// A changed publication, lost claim or other claimant invalidates the plan.
const transferOwner = ` FROM franchise_services s
 CROSS JOIN LATERAL (VALUES(s.live)) AS route(doc)
 JOIN franchise_claims h ON h.service=s.id AND h.resource='host:'||(s.live->>'Domain')
 JOIN franchise_claims g ON g.service=s.id AND g.resource='external:'||(s.live->>'External')
 WHERE s.deletion IS NULL AND s.published>0 AND NOT EXISTS (
   SELECT FROM franchise_services other WHERE other.id<>s.id AND
   (other.draft->>'Domain'=s.live->>'Domain' OR other.live->>'Domain'=s.live->>'Domain'))`

// A franchise may change its own route, never an address assigned to
// another service, a primary node, or a separately installed site.
const transferAvailable = ` AND NOT EXISTS (
 SELECT FROM nodes WHERE lower(domain)=route.doc->>'Domain' AND status<>'removed'
 UNION ALL SELECT FROM node_domains d JOIN nodes n ON n.id=d.node_id WHERE lower(d.domain)=route.doc->>'Domain' AND n.status<>'removed'
 UNION ALL SELECT FROM franchise_partner_domains WHERE host=route.doc->>'Domain'
   AND (service<>s.id OR squad<>route.doc->>'External') AND expires>now()
 UNION ALL SELECT FROM subscription_page_instances WHERE lower(domain)=route.doc->>'Domain'
   OR lower(split_part(split_part(split_part(public_base_url,'://',2),'/',1),':',1))=route.doc->>'Domain'
 UNION ALL SELECT FROM decoy_site_deployments WHERE lower(domain)=route.doc->>'Domain'
 UNION ALL SELECT FROM system_settings WHERE key LIKE 'delivery.pool.v1.%' AND value_json->>'requested'=route.doc->>'Domain'
 UNION ALL SELECT FROM system_settings WHERE key='` + subpool.Prefix + `'||(route.doc->>'Domain') AND
   (value_json->>'project' IS DISTINCT FROM s.project_id OR value_json->>'connection' IS DISTINCT FROM route.doc->>'Connection'
    OR value_json @> '{"initial":true}'))`

// Unpublished managed names have no default gateway. Allow a reservation
// for a free draft or a complete binding of this very service, never for a
// historical claim, an active HTTPS grant or a different service's address.
const managedDraft = ` FROM franchise_services s
 CROSS JOIN LATERAL (VALUES(s.draft)) AS route(doc)
 WHERE s.project_id=$1 AND s.draft->>'Connection'=$2 AND s.draft->>'Domain'<>''
 AND NOT (s.draft @> '{"PartnerDomain":true}') AND s.deletion IS NULL
 AND s.published IS NULL AND s.live IS NULL
 AND NOT EXISTS (SELECT FROM franchise_services other WHERE other.id<>s.id AND
   (other.draft->>'Domain'=s.draft->>'Domain' OR other.live->>'Domain'=s.draft->>'Domain'))
 AND NOT EXISTS (SELECT FROM franchise_partner_domains WHERE host=s.draft->>'Domain' AND expires>now())
 AND NOT EXISTS (SELECT FROM franchise_claims h WHERE h.resource='host:'||(s.draft->>'Domain') AND
   (h.service<>s.id OR NOT EXISTS (SELECT FROM franchise_claims g WHERE g.service=s.id AND g.resource='external:'||(s.draft->>'External'))))
 ` + transferAvailable

func ManagedDrafts(ctx context.Context, tx *sql.Tx, project, connection string) (map[string]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT s.draft->>'Domain',s.id`+managedDraft, project, connection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]string{}
	for rows.Next() {
		var host, id string
		if err := rows.Scan(&host, &id); err != nil {
			return nil, err
		}
		result[host] = id
	}
	return result, rows.Err()
}

// The Engine's LockDraft applies to PartnerDomain drafts. A zone reservation
// keeps its original mode and is locked against publication in the same way.
func LockManagedDraft(ctx context.Context, tx *sql.Tx, project, connection, host, id string, revision int64) error {
	var found string
	if !CanRouteHost(project, connection, host) || tx.QueryRowContext(ctx, `SELECT s.id`+managedDraft+`
 AND s.id=$3 AND s.draft->>'Domain'=$4 AND s.revision=$5 FOR NO KEY UPDATE OF s NOWAIT`,
		project, connection, id, host, revision).Scan(&found) != nil {
		return ErrConflict
	}
	return nil
}

func LiveTransfers(ctx context.Context, tx *sql.Tx, project, connection string) (map[string]Transfer, error) {
	rows, err := tx.QueryContext(ctx, `SELECT s.id,s.live->>'Domain',s.live->>'External',s.published,
 (SELECT value_json FROM system_settings WHERE key=$3||(s.live->>'Domain'))`+transferOwner+transferAvailable+
		` AND s.project_id=$1 AND s.live->>'Connection'=$2`, project, connection, transferPrefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]Transfer{}
	for rows.Next() {
		v := Transfer{Target: subpool.Entry{Project: project, Connection: connection}}
		var raw []byte
		if err = rows.Scan(&v.Service, &v.Target.Domain, &v.Squad, &v.Published, &raw); err != nil {
			return nil, err
		}
		if !v.Valid() {
			continue
		}
		var pending Transfer
		if raw != nil && json.Unmarshal(raw, &pending) == nil && pending.Service == v.Service && pending.Squad == v.Squad &&
			pending.Published == v.Published && pending.Target.Domain == v.Target.Domain && pending.Target.Project == project && pending.Target.Connection == connection {
			v = pending
		}
		result[v.Target.Domain] = v
	}
	return result, rows.Err()
}

// The caller holds subpool.Read(..., true), including when no active pool
// entry exists yet. Lock the publication too, in competition with Change.
func (v Transfer) Lock(ctx context.Context, tx *sql.Tx) error {
	e := v.Target
	var id string
	if !v.Valid() || tx.QueryRowContext(ctx, `SELECT s.id`+transferOwner+transferAvailable+`
 AND s.id=$1 AND s.project_id=$2 AND s.live->>'Connection'=$3 AND s.live->>'Domain'=$4
 AND s.live->>'External'=$5 AND s.published=$6
 FOR NO KEY UPDATE OF s NOWAIT FOR SHARE OF h,g NOWAIT`, v.Service, e.Project, e.Connection, e.Domain, v.Squad, v.Published).Scan(&id) != nil {
		return ErrConflict
	}
	return nil
}

func (s Service) CheckTransfer(ctx context.Context, v Transfer) bool {
	e := v.Target
	if v.Until <= time.Now().Unix() || !v.Valid() {
		return false
	}
	routes, err := managedRoutes(ctx, s.DB, s.Vault)
	if err != nil {
		return false
	}
	cfg, ok := routes.resolve(partnerHost{e.Project, e.Connection, v.Service, e.Domain}, e)
	return ok && verifyGateway(ctx, Config{Domain: e.Domain, External: v.Squad}, cfg.proof(v.Service, e.Domain, v.Squad)) == nil
}

func (v Transfer) Finish(ctx context.Context, tx *sql.Tx, activate bool) error {
	e := v.Target
	if activate {
		if !e.HTTPS || !e.Ready() || v.Until <= time.Now().Unix() {
			return ErrConflict
		}
		if err := subpool.Save(ctx, tx, e); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO franchise_partner_domains(host,service,squad,expires)
 VALUES ($1,$2,$3,now()+interval '60 minutes') ON CONFLICT(host) DO UPDATE
 SET service=$2,squad=$3,expires=excluded.expires
 WHERE (franchise_partner_domains.service=$2 AND franchise_partner_domains.squad=$3) OR franchise_partner_domains.expires<=now()`, e.Domain, v.Service, v.Squad)
		if err != nil {
			return err
		}
		if count, _ := res.RowsAffected(); count != 1 {
			return ErrConflict
		}
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM system_settings WHERE key=$1", TransferKey(e.Domain))
	return err
}

func (s Service) transferChallenges(ctx context.Context, routes partnerRoutes, cfg edgeSettings, data map[string]edgeGrant) error {
	scope, params := routes.grantScope(cfg.IP)
	args := append([]any{transferPrefix, time.Now().Unix(), cfg.IP}, params...)
	rows, err := s.DB.QueryContext(ctx, `SELECT s.id,s.project_id,s.live->>'Connection',s.live->>'Domain',s.live->>'External',s.published,
 (SELECT value_json FROM system_settings WHERE key=$1||(s.live->>'Domain'))`+transferOwner+`
 AND EXISTS(SELECT FROM system_settings WHERE key=$1||(s.live->>'Domain')
 AND value_json->'target'->>'ip'=$3 AND value_json->'until'>to_jsonb($2::bigint))`+scope, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var h partnerHost
		var squad string
		var published int64
		if err = rows.Scan(&h.service, &h.project, &h.connection, &h.domain, &squad, &published, &raw); err != nil {
			return err
		}
		var v Transfer
		if json.Unmarshal(raw, &v) != nil || !v.Valid() || v.Until <= time.Now().Unix() || h.service != v.Service || squad != v.Squad || published != v.Published {
			continue
		}
		dest, ok := routes.resolve(h, v.Target)
		if _, exists := data[h.domain]; exists || !ok || cfg != dest {
			continue
		}
		data[h.domain] = edgeGrant{External: squad, Proof: cfg.proof(h.service, h.domain, squad), Expires: v.Until, Live: false}
	}
	return rows.Err()
}
