package franchise

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
)

// Never derive deletable resources from the draft or from a name match.
// The setup journal only records UUIDs acknowledged by a successful create.
type allocation struct {
	Connection, Squad, Page, Name string
}
type squadInfo struct {
	Option
	Info struct{ MembersCount *int }
}
type remoteIndex struct {
	groups []squadInfo
	pages  []Option
}

func (r remote) inventory(ctx context.Context) (remoteIndex, error) {
	var groups struct {
		Total          *int
		ExternalSquads []squadInfo
	}
	var pages struct {
		Total   *int
		Configs []Option
	}
	if r.call(ctx, "GET", "/external-squads", nil, &groups) != nil || groups.ExternalSquads == nil || groups.Total == nil || *groups.Total != len(groups.ExternalSquads) ||
		r.call(ctx, "GET", "/subscription-page-configs", nil, &pages) != nil || pages.Configs == nil || pages.Total == nil || *pages.Total != len(pages.Configs) {
		return remoteIndex{}, errRemote
	}
	return remoteIndex{groups.ExternalSquads, pages.Configs}, nil
}

var errShared = errors.New("У объекта Remnawave изменился владелец, состав или привязка. Проверьте сквад и страницу перед продолжением.")
var errAccount = errors.New("Не удалось подтвердить принадлежность или удаление подписки в Remnawave. Проверьте доступ к панели и пользователя.")

// Recheck before each mutation. A manually adopted object, an extra subscriber,
// or a second squad sharing a page must never be removed with the franchise.
func (a *allocation) inspect(ctx context.Context, tx *sql.Tx, id string, index remoteIndex, members int) error {
	var hasGroup, hasPage, other bool
	if a.Squad != "" {
		if !uuidRE.MatchString(a.Squad) {
			return errShared
		}
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM franchise_services WHERE id<>$1 AND
   (draft->>'External'=$2 OR live->>'External'=$2) UNION ALL SELECT FROM franchise_claims WHERE service<>$1 AND resource='external:'||$2)`, id, a.Squad).Scan(&other); err != nil {
			return ErrUnavailable
		}
		if other {
			return errShared
		}
	}
	for _, g := range index.groups {
		if a.Squad != "" && g.ID == a.Squad {
			if g.Name != a.Name || g.Page != "" && g.Page != a.Page || g.Info.MembersCount == nil || *g.Info.MembersCount > members {
				return errShared
			}
			hasGroup = true
		} else if a.Page != "" && g.Page == a.Page {
			return errShared
		}
	}
	for _, p := range index.pages {
		if a.Page != "" && p.ID == a.Page {
			if !uuidRE.MatchString(a.Page) || p.Name != a.Name {
				return errShared
			}
			hasPage = true
		}
	}
	if !hasGroup {
		a.Squad = ""
	}
	if !hasPage {
		a.Page = ""
	}
	return nil
}
func (s Service) removeAllocation(ctx context.Context, tx *sql.Tx, pid, id string, a allocation) error {
	r, e := s.remna(ctx, pid, a.Connection)
	if e != nil {
		return e
	}
	listing, e := r.inventory(ctx)
	if e != nil {
		return e
	}
	if e = a.inspect(ctx, tx, id, listing, 0); e != nil {
		return e
	}
	for _, page := range []bool{false, true} {
		if page && a.Page != "" {
			_ = r.call(ctx, "DELETE", "/subscription-page-configs/"+a.Page, nil, nil)
		} else if !page && a.Squad != "" {
			_ = r.call(ctx, "DELETE", "/external-squads/"+a.Squad, nil, nil)
		} else {
			continue
		}
		// A 204 or a lost response both require an authoritative readback.
		listing, e = r.inventory(ctx)
		if e != nil {
			return e
		}
		if e = a.inspect(ctx, tx, id, listing, 0); e != nil {
			return e
		}
		if a.Squad != "" || page && a.Page != "" {
			return errRemote
		}
	}
	return nil
}

func (s Service) removeAccess(ctx context.Context, tx *sql.Tx, pid, id string, c Config) (bool, error) {
	var chat, remoteID int64
	var slot string
	e := tx.QueryRowContext(ctx, "SELECT chat,slot,remote_id FROM franchise_access WHERE service=$1 ORDER BY chat,slot LIMIT 1 FOR UPDATE", id).Scan(&chat, &slot, &remoteID)
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	if e != nil || remoteID <= 0 || chat <= 0 || slot != "main" && slot != "wl" || !uuidRE.MatchString(c.External) {
		return false, errAccount
	}
	r, e := s.remna(ctx, pid, c.Connection)
	if e != nil {
		return false, e
	}
	v, e := r.lookup(ctx, id, chat, slot, c)
	if e == nil {
		if v.ID != remoteID {
			return false, errAccount
		}
		_ = r.call(ctx, "DELETE", "/users/"+strconv.FormatInt(remoteID, 10), nil, nil)
		_, e = r.lookup(ctx, id, chat, slot, c)
	}
	if !errors.Is(e, errMissing) {
		return false, errAccount
	}
	// A renamed account may disappear from the username index but still
	// exist under the original numeric ID. Never discard that association.
	var existing account
	if !errors.Is(r.call(ctx, "GET", "/users/"+strconv.FormatInt(remoteID, 10), nil, &existing), errMissing) {
		return false, errAccount
	}
	if _, e = tx.ExecContext(ctx, "DELETE FROM franchise_access WHERE service=$1 AND chat=$2 AND slot=$3 AND remote_id=$4", id, chat, slot, remoteID); e != nil {
		return false, ErrUnavailable
	}
	return true, nil
}
