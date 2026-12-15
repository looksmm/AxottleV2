package flowtools

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"
)

// Only a successful deployment knows which shared inbound actually survived
// merging. Never provision monitoring from a draft, selector or hidden host.
func syncHealthEntries(ctx context.Context, db *sql.DB, rw *remnawaveClient, connection string, entries []pushedEntry) error {
	var squad, user, short string
	err := db.QueryRowContext(ctx, `SELECT squad_uuid,user_uuid,subscription_uuid FROM health_service_users
 WHERE connection_id=$1 AND probe_enabled AND provision_status='ok' AND squad_name='axottle-health' AND user_username='axottle-health-probe'`, connection).Scan(&squad, &user, &short)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return grantHealthEntries(ctx, rw, squad, user, short, entries)
}

func grantHealthEntries(ctx context.Context, rw *remnawaveClient, squad, user, short string, entries []pushedEntry) error {
	const name = "axottle-health"
	invalid := errors.New("не удалось подтвердить отдельный сквад мониторинга и его пользователя")
	if !remnaUUID.MatchString(squad) || user == "" || short == "" {
		return invalid
	}
	a := transitAccess{name: name, squad: squad}
	current, err := a.readSquad(ctx, rw, 1)
	if err != nil {
		return err
	}
	next := slices.Clone(current)
	for _, entry := range entries {
		if !remnaUUID.MatchString(entry.InboundUUID) {
			return errors.New("вход мониторинга не подтверждён")
		}
		if !slices.Contains(next, entry.InboundUUID) {
			next = append(next, entry.InboundUUID)
		}
	}
	if len(current) == len(next) {
		return nil
	}
	var u struct {
		ID                                json.Number
		UUID, Username, ShortUUID, Status string
		ExpireAt                          time.Time
		ActiveInternalSquads              []remnaSquadRef
	}
	if err := rw.call(ctx, http.MethodGet, "/users/by-username/axottle-health-probe", nil, &u); err != nil {
		return err
	}
	// Older installations stored Remnawave's numeric ID in user_uuid.
	id, err := u.ID.Int64()
	identity := remnaUUID.MatchString(user) && u.UUID == user || err == nil && id > 0 && u.ID.String() == user
	if !identity || u.Username != "axottle-health-probe" || u.ShortUUID != short || u.Status != "ACTIVE" || !u.ExpireAt.After(time.Now()) || !slices.Contains(u.ActiveInternalSquads, remnaSquadRef{UUID: squad, Name: name}) {
		return invalid
	}
	// A PATCH replaces the entire list. Preserve existing access and abort on drift.
	before, err := a.readSquad(ctx, rw, 1)
	if err != nil || !slices.Equal(before, current) {
		return invalid
	}
	patchErr := rw.call(ctx, http.MethodPatch, "/internal-squads", map[string]any{"uuid": squad, "inbounds": next}, nil)
	after, err := a.readSquad(ctx, rw, 1)
	slices.Sort(next)
	if err != nil || !slices.Equal(after, next) {
		return errors.Join(invalid, patchErr, err)
	}
	return nil
}

// GrantPublishedHealth backfills the same dedicated account on upgrades.
func GrantPublishedHealth(ctx context.Context, db *sql.DB, base, token, connection, squad string, ids []string) error {
	var user, short string
	err := db.QueryRowContext(ctx, `SELECT user_uuid,subscription_uuid FROM health_service_users
 WHERE connection_id=$1 AND squad_uuid=$2 AND probe_enabled AND provision_status='ok' AND squad_name='axottle-health' AND user_username='axottle-health-probe'`, connection, squad).Scan(&user, &short)
	if err != nil {
		return err
	}
	rw := &remnawaveClient{base: base, token: token, http: &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	var entries []pushedEntry
	for _, id := range ids {
		entries = append(entries, pushedEntry{InboundUUID: id})
	}
	return grantHealthEntries(ctx, rw, squad, user, short, entries)
}
