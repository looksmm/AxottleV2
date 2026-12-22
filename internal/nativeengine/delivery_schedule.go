package nativeengine

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/looksmm/AxottleV2/internal/franchise"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

const preparationStateSQL = `CASE WHEN value_json->>'state'='started' AND updated_at < clock_timestamp()-interval '2 minutes'
 THEN 'failed' ELSE coalesce(value_json->>'state','') END`

func preparationState(ctx context.Context, tx *sql.Tx, key, version string) (string, error) {
	var state string
	err := tx.QueryRowContext(ctx, "SELECT "+preparationStateSQL+" FROM system_settings WHERE key=$1 AND value_json->>'version'=$2", key, version).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return state, err
}

func (a *APIPlane) matchesDeliveryDNS(ctx context.Context, tx *sql.Tx, cfg subpage.Server, t deliveryTarget) bool {
	var record franchise.Record
	record.ID = t.ID
	record.Project = cfg.Project
	record.Draft.Connection = cfg.Connection
	record.Draft.PartnerDomain = true
	record.Draft.Domain = t.Domain
	edge := a.deliveryDNS(ctx, tx, []franchise.Record{record})
	return t.IP != "" && t.TXT != "" && edge.Target(t.ID) == t.IP && edge.TXT[t.ID] == t.TXT
}

// Approval applies only to this unpublished draft, DNS proof and connection.
// A different revision needs a new, explicit decision.
func lockPreparationDraft(ctx context.Context, tx *sql.Tx, cfg subpage.Server, t deliveryTarget) error {
	var id string
	if cfg.CheckOnly || !t.CanSchedule || t.Kind != "draft" || !t.Managed || t.Bound || t.TXT == "" || t.IP == "" {
		return subpage.ErrChanged
	}
	return tx.QueryRowContext(ctx, `SELECT s.id FROM franchise_services s JOIN remnawave_connections c ON c.project_id=s.project_id AND c.id=$4
 WHERE s.project_id=$1 AND s.id=$2 AND s.revision=$3 AND s.published IS NULL AND s.deletion IS NULL
 AND s.draft->>'Connection'=c.id AND s.draft->>'Domain'=$5 AND s.draft @> '{"PartnerDomain":true}'
 AND NOT EXISTS (SELECT FROM franchise_claims h JOIN franchise_claims x ON h.service=x.service
 WHERE h.service=s.id AND h.resource='host:'||(s.draft->>'Domain') AND x.resource='external:'||(s.draft->>'External'))
 AND rtrim(trim(c.api_url),'/')=$6 FOR SHARE OF s,c NOWAIT`, cfg.Project, t.ID, t.revision, cfg.Connection, t.Domain, t.base).Scan(&id)
}

func changePreparation(ctx context.Context, tx *sql.Tx, cfg subpage.Server, t deliveryTarget, action string, op *Operator) error {
	if err := lockPreparationDraft(ctx, tx, cfg, t); err != nil {
		return subpage.ErrChanged
	}
	key := policyKey(cfg.Project, cfg.Connection, t.ID)
	state, err := preparationState(ctx, tx, key, t.Version)
	if err != nil {
		return err
	}
	if state == "started" || (state == "waiting") != (action == "cancel") {
		return subpage.ErrChanged
	}
	next := "waiting"
	if action == "cancel" {
		next = "canceled"
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO system_settings(key,value_json,updated_at)
 VALUES($1,jsonb_build_object('version',$2::text,'state',$3::text,'actor',$4::text),clock_timestamp())
 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=excluded.updated_at`, key, t.Version, next, op.ID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,status,metadata_json)
 VALUES('admin',$1,$2,'franchise',$3,'ok',jsonb_build_object('project_id',$4::text))`, op.Username, "delivery."+action, t.ID, cfg.Project)
	return err
}

// Commit the claim before invoking Remnawave. A timeout or process restart
// must never replay a request whose outcome is unknown.
func (a *APIPlane) claimPreparation(ctx context.Context, cfg subpage.Server, t deliveryTarget) (string, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	key := policyKey(cfg.Project, cfg.Connection, t.ID)
	version, err := lockDelivery(ctx, tx, key)
	if err != nil || version != t.Version || version == "" {
		return "", err
	}
	var actor string
	err = tx.QueryRowContext(ctx, `SELECT value_json->>'actor' FROM system_settings WHERE key=$1 AND value_json->>'state'='waiting' FOR UPDATE`, key).Scan(&actor)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !a.matchesDeliveryDNS(ctx, tx, cfg, t) {
		return "", subpage.ErrChanged
	}
	if err := lockPreparationDraft(ctx, tx, cfg, t); err != nil {
		return "", err
	}
	var id string
	err = tx.QueryRowContext(ctx, `SELECT id FROM admins WHERE id=$1 AND status='active' AND is_bootstrap_superuser FOR SHARE`, actor).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	next, status := "started", "ok"
	if id == "" {
		next, status = "failed", "error"
	}
	if _, err := tx.ExecContext(ctx, `UPDATE system_settings SET value_json=value_json||jsonb_build_object('state',$2::text),updated_at=clock_timestamp() WHERE key=$1`, key, next); err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,status,metadata_json)
 VALUES('system','delivery-agent','delivery.claim','franchise',$1,$2,jsonb_build_object('project_id',$3::text))`, t.ID, status, cfg.Project)
	if err != nil {
		return "", err
	}
	return id, tx.Commit()
}

func (a *APIPlane) prepareWhenReady(ctx context.Context, cfg subpage.Server, t deliveryTarget) {
	actor, err := a.claimPreparation(ctx, cfg, t)
	if err != nil || actor == "" {
		return
	}
	key := policyKey(cfg.Project, cfg.Connection, t.ID)
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	version, err := lockDelivery(ctx, tx, key)
	if err != nil || version != t.Version {
		return
	}
	state, err := preparationState(ctx, tx, key, version)
	if err != nil || state != "started" {
		return
	}
	current, err := subpage.LoadServer(cfg.Project, cfg.Connection)
	next, status := "failed", "error"
	if err == nil && current != nil && !current.CheckOnly && deliveryInventory(current) == deliveryInventory(&cfg) && a.matchesDeliveryDNS(ctx, tx, cfg, t) {
		// The domain service rechecks the draft revision, DNS and HTTPS itself.
		child, cancel := context.WithTimeout(ctx, 45*time.Second)
		err = a.prepareDelivery(child, tx, cfg, &t, actor)
		cancel()
		if err == nil {
			next, status = "done", "ok"
		}
	}
	// Provision may have produced a new draft revision before HTTPS failed.
	// Carry the outcome to that revision only. Never copy a waiting approval.
	if _, err := tx.ExecContext(ctx, `UPDATE system_settings SET value_json=value_json||jsonb_build_object('state',$2::text,'version',$3::text),updated_at=clock_timestamp() WHERE key=$1`, key, next, deliveryTargetVersion(cfg, t)); err != nil {
		return
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,status,metadata_json)
 VALUES('system','delivery-agent','delivery.prepare','franchise',$1,$2,jsonb_build_object('project_id',$3::text))`, t.ID, status, cfg.Project); err != nil {
		return
	}
	if tx.Commit() == nil {
		select {
		case a.delivery.wake <- struct{}{}:
		default:
		}
	}
}
