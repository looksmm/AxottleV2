package flowtools

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// New profiles can become live before commitSharedTransitApply records their
// owner. Only trust the exact binding confirmed by this Flow, never its name.
type profileJournal struct {
	db                              *sql.DB
	project, connection, flow, plan string
}

type profileReceipt struct {
	Connection string            `json:"connection"`
	Remote     string            `json:"remote"`
	Profile    string            `json:"profile"`
	Name       string            `json:"name"`
	Hash       string            `json:"hash"`
	Inbounds   []remnaInboundRef `json:"inbounds"`
}

func profileProof(connection string, n remnaNode, p remnaConfigProfile) (profileReceipt, error) {
	var zero profileReceipt
	if connection == "" || n.UUID == "" || p.UUID == "" || p.UUID != n.ConfigProfile.ActiveConfigProfileUUID || !isAxottleManagedProfileName(p.Name) || p.Config == nil || len(n.ConfigProfile.ActiveInbounds) == 0 {
		return zero, errors.New("не удалось подтвердить привязку нового профиля")
	}
	refs := slices.Clone(n.ConfigProfile.ActiveInbounds)
	for _, in := range refs {
		if in.UUID == "" || in.Tag == "" || findInboundUUID(p.Inbounds, in.Tag) != in.UUID || !profileContainsInboundTag(p.Config, in.Tag) {
			return zero, errors.New("активные входы расходятся с новым профилем")
		}
	}
	slices.SortFunc(refs, func(a, b remnaInboundRef) int {
		return strings.Compare(a.UUID, b.UUID)
	})
	body, err := json.Marshal(p.Config)
	if err != nil {
		return zero, err
	}
	return profileReceipt{connection, n.UUID, p.UUID, p.Name, fmt.Sprintf("%x", sha256.Sum256(body)), refs}, nil
}

func (j *profileJournal) confirm(ctx context.Context, id string, g *profileGuard) error {
	proof, e := profileProof(j.connection, g.node, g.live)
	if e != nil {
		return e
	}
	raw, e := json.Marshal(proof)
	if e != nil {
		return e
	}
	var plan string
	return j.db.QueryRowContext(ctx, `UPDATE core_flow_apply_operations
 SET confirmed_profiles=jsonb_set(confirmed_profiles,ARRAY[$4::text],$5::jsonb),updated_at=now()
 WHERE project_id=$1 AND flow_id=$2 AND plan_id=$3 AND status='reconciliation_required' RETURNING plan_id`, j.project, j.flow, j.plan, id, string(raw)).Scan(&plan)
}

// Only retire the exact receipt that was just rolled back. Other nodes in
// this apply may already be live and still need their recovery evidence.
func (j *profileJournal) forgetReverted(ctx context.Context, g profileGuard) error {
	proof, err := profileProof(j.connection, g.node, g.live)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(proof)
	if err != nil {
		return err
	}
	_, err = j.db.ExecContext(ctx, `UPDATE core_flow_apply_operations
 SET confirmed_profiles=confirmed_profiles-$4::text,updated_at=now()
 WHERE project_id=$1 AND flow_id=$2 AND plan_id=$3 AND status='reconciliation_required'
 AND confirmed_profiles->$4::text=$5::jsonb`, j.project, j.flow, j.plan, g.meta.ID, string(raw))
	return err
}

func (j *profileJournal) lookup(ctx context.Context, id string, n remnaNode) (profileReceipt, error) {
	var proof profileReceipt
	if j == nil || len(n.ConfigProfile.ActiveInbounds) == 0 {
		return proof, nil
	}
	var raw []byte
	// An operator may have verified and retired an old interrupted operation.
	// Such evidence expires on the first successful apply.
	e := j.db.QueryRowContext(ctx, `SELECT o.confirmed_profiles->$3::text FROM core_flow_apply_operations o
 WHERE o.project_id=$1 AND o.flow_id=$2 AND o.confirmed_profiles ? $3
 AND (o.status='reconciliation_required' OR
 (o.status='interrupted' AND NOT EXISTS (SELECT FROM core_flow_apply_operations a WHERE a.project_id=$1 AND a.flow_id=$2 AND a.status='applied' AND a.updated_at>=o.updated_at)))
 ORDER BY o.updated_at DESC LIMIT 1`, j.project, j.flow, id).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return proof, nil
	}
	if e != nil || json.Unmarshal(raw, &proof) != nil || proof.Connection != j.connection || proof.Remote != n.UUID || proof.Profile == "" || proof.Profile != n.ConfigProfile.ActiveConfigProfileUUID {
		return profileReceipt{}, errors.New("привязка прерванного применения не подтверждена")
	}
	return proof, nil
}
