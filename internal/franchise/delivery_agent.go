package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// The setup journal, both current claims and the live revision must agree.
// Draft changes and bot heartbeats leave the publication number alone.
type deliveryOwner struct {
	version string
	base    string
}

type deliveryQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func deliveryBase(base string) string {
	return strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(base), "/"), "/api") + "/api"
}

func deliveryOwnership(ctx context.Context, db deliveryQuery, pid, cid string, d DeliveryDomain, lock bool) (deliveryOwner, error) {
	query := `SELECT c.xmin::text,c.api_url,EXISTS(
 SELECT FROM franchise_setup other WHERE other.service<>s.id AND (other.page=f.page OR other.squad=f.squad))
 FROM franchise_services s
 JOIN remnawave_connections c ON c.project_id=s.project_id AND c.id=$2
 JOIN franchise_claims h ON h.service=s.id AND h.resource='host:'||$4
 JOIN franchise_claims x ON x.service=s.id AND x.resource='external:'||$5
 JOIN franchise_setup f ON f.service=s.id AND f.connection=c.id AND f.squad=$5 AND f.page=$6
 WHERE s.project_id=$1 AND s.id=$3 AND s.deletion IS NULL AND s.published>0 AND s.published::text=$7
 AND s.live->>'Connection'=c.id AND s.live->>'Domain'=$4 AND s.live->>'External'=$5
 AND (s.live @> '{"PartnerDomain":true}')=$8`
	if lock {
		// Change and purge take a conflicting lock on the same service.
		// Never queue behind a publication or another reconciliation.
		query += " FOR NO KEY UPDATE OF s NOWAIT FOR SHARE OF c,h,x,f NOWAIT"
	}
	var owner deliveryOwner
	var shared bool
	err := db.QueryRowContext(ctx, query, pid, cid, d.ID, d.Domain, d.Squad, d.Page, d.Published, d.Partner).Scan(&owner.version, &owner.base, &shared)
	if errors.Is(err, sql.ErrNoRows) {
		return deliveryOwner{}, ErrConflict
	}
	if err != nil {
		return deliveryOwner{}, ErrUnavailable
	}
	if shared {
		return deliveryOwner{}, errShared
	}
	owner.base = deliveryBase(owner.base)
	return owner, nil
}

// Some list responses omit total. If present it must match the full array.
func deliveryCount(total json.RawMessage, length int) bool {
	n := -1
	return total == nil || json.Unmarshal(total, &n) == nil && n == length
}

// A 206 response can contain a valid JSON list without a total. A partial
// catalog cannot establish that the saved page belongs to just one squad.
func (r remote) deliveryRead(ctx context.Context, path string, out any) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.base+path, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	req.Header.Set("Cache-Control", "no-cache")
	res, err := remoteClient.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var env struct{ Response json.RawMessage }
	return res.StatusCode == http.StatusOK && res.Header.Get("Content-Range") == "" &&
		readProviderJSON(res, 12<<20, &env) && json.Unmarshal(env.Response, out) == nil
}

// The ordinary catalog filters entries and decodes a missing page UUID as
// empty. For a write, require complete lists and an explicit empty binding.
func (r remote) deliveryLink(ctx context.Context, d DeliveryDomain, name string, requireExclusive bool) (string, error) {
	var pages struct {
		Total   json.RawMessage
		Configs []Option
	}
	if !r.deliveryRead(ctx, "/subscription-page-configs", &pages) ||
		pages.Configs == nil || !deliveryCount(pages.Total, len(pages.Configs)) {
		return "unavailable", errRemote
	}
	found := false
	for _, p := range pages.Configs {
		if !uuidRE.MatchString(p.ID) || p.Name == "" {
			return "unavailable", errRemote
		}
		if p.ID == d.Page || p.Name == name {
			if found || p.ID != d.Page || p.Name != name {
				return "manual", nil
			}
			found = true
		}
	}
	if !found {
		return "manual", nil
	}
	var groups struct {
		Total          json.RawMessage
		ExternalSquads []struct {
			ID   string          `json:"uuid"`
			Name string          `json:"name"`
			Page json.RawMessage `json:"subpageConfigUuid"`
		}
	}
	if !r.deliveryRead(ctx, "/external-squads", &groups) ||
		groups.ExternalSquads == nil || !deliveryCount(groups.Total, len(groups.ExternalSquads)) {
		return "unavailable", errRemote
	}
	state := ""
	for _, g := range groups.ExternalSquads {
		var page string
		if !uuidRE.MatchString(g.ID) || g.Name == "" {
			return "unavailable", errRemote
		}
		// A read-only diagnosis of this squad need not infer whether an
		// unrelated squad with a missing field owns the page.
		if !requireExclusive && g.ID != d.Squad && g.Name != name && g.Page == nil {
			continue
		}
		if json.Unmarshal(g.Page, &page) != nil {
			return "unavailable", errRemote
		}
		if g.ID != d.Squad {
			if g.Name == name || page == d.Page {
				return "manual", nil
			}
			continue
		}
		if state != "" || g.Name != name {
			return "manual", nil
		}
		switch page {
		case d.Page:
			state = "linked"
		case "":
			state = "unbound"
		default:
			return "manual", nil
		}
	}
	if state == "" {
		return "manual", nil
	}
	return state, nil
}

// ReconcileDeliveryPage checks one exact published pair. Only a confirmed
// empty link can be repaired. The remote API provides no compare-and-set,
// so opt in only for pairs exclusively administered by Axottle.
func (s Service) ReconcileDeliveryPage(ctx context.Context, pid, cid string, expected DeliveryDomain, expectedBase string, apply bool) (string, error) {
	if s.DB == nil || pid == "" || cid == "" || strings.TrimSpace(expectedBase) == "" || !idRE.MatchString(expected.ID) ||
		!domainRE.MatchString(expected.Domain) || len(expected.Domain) > 253 || expected.Published == "" {
		return "changed", ErrConflict
	}
	if !uuidRE.MatchString(expected.Page) || !uuidRE.MatchString(expected.Squad) {
		return "manual", nil
	}
	owner, err := deliveryOwnership(ctx, s.DB, pid, cid, expected, false)
	if err != nil {
		return deliveryFailure(err)
	}
	if owner.base != deliveryBase(expectedBase) {
		return "changed", ErrConflict
	}
	r, err := s.remna(ctx, pid, cid)
	if err != nil {
		return "unavailable", ErrUnavailable
	}
	if r.base != owner.base {
		return "changed", ErrConflict
	}
	name := "FR_" + hash(expected.ID + "/" + cid)[:14]
	state, err := r.deliveryLink(ctx, expected, name, false)
	if err != nil {
		return state, err
	}
	write := apply && state == "unbound"
	// Most runs only read, without holding a row lock across HTTP.
	var db deliveryQuery = s.DB
	var tx *sql.Tx
	if write {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		tx, err = s.DB.BeginTx(ctx, nil)
		if err != nil {
			return "unavailable", ErrUnavailable
		}
		defer tx.Rollback()
		db = tx
	}
	current, err := deliveryOwnership(ctx, db, pid, cid, expected, write)
	if err != nil {
		return deliveryFailure(err)
	}
	if current != owner {
		return "changed", ErrConflict
	}
	if !write {
		return state, nil
	}
	state, err = r.deliveryLink(ctx, expected, name, true)
	if err != nil || state != "unbound" {
		return state, err
	}
	// The response may be lost after a successful PATCH. Never retry a write
	// in this pass. Confirm the final state independently, including ownership.
	_ = r.call(ctx, "PATCH", "/external-squads", obj{"uuid": expected.Squad, "subpageConfigUuid": expected.Page}, nil)
	if state, err = r.deliveryLink(ctx, expected, name, true); err != nil || state != "linked" {
		return "unavailable", errRemote
	}
	if tx.Commit() != nil {
		return "unavailable", ErrUnavailable
	}
	return "restored", nil
}

func deliveryFailure(err error) (string, error) {
	switch err {
	case ErrConflict:
		return "changed", ErrConflict
	case errShared:
		return "manual", nil
	default:
		return "unavailable", ErrUnavailable
	}
}
