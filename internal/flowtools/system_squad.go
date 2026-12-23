package flowtools

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/flowstore"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

type systemAccess struct {
	db       *sql.DB
	registry flowconfig.SystemRegistry
	flow     string
	required []string
}
type systemUser struct {
	ID                          int64
	Username, Status, VlessUUID string
	ExpireAt                    time.Time
	ActiveInternalSquads        []remnaSquadRef
}

func serviceName(flow string) string { return "axottle-cu-" + shortIDPrefix(flow) + "-transit" }

func readSystemUser(ctx context.Context, rw *remnawaveClient, name string) (systemUser, error) {
	var u systemUser
	if e := rw.call(ctx, http.MethodGet, "/users/by-username/"+url.PathEscape(name), nil, &u); e != nil {
		return u, e
	}
	if u.ID <= 0 || u.Username != name || u.Status != "ACTIVE" || !u.ExpireAt.After(time.Now()) || !remnaUUID.MatchString(u.VlessUUID) {
		return u, fmt.Errorf("проверьте служебную учётную запись %s", name)
	}
	return u, nil
}
func (u systemUser) belongs(id string) bool {
	return len(u.ActiveInternalSquads) == 1 && u.ActiveInternalSquads[0] == (remnaSquadRef{UUID: id, Name: flowconfig.SystemSquad})
}

func (s *systemAccess) union(flow string, selected []string) []string {
	ids := slices.Clone(selected)
	for key, m := range s.registry.Members {
		if key != flow {
			ids = append(ids, m.Inbounds...)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// A crash between granting an inbound and switching the entry must not
// make the next reconciliation mistake our own grant for an unknown one.
func (s *systemAccess) allowed() []string {
	ids := s.union("", nil)
	for _, m := range s.registry.Members {
		ids = append(ids, m.Pending...)
	}
	return ids
}

// Confirm every registered user by ID and name against this Remnawave.
// Counting alone would miss replacing a service member with an ordinary user.
func (s *systemAccess) verify(ctx context.Context, rw *remnawaveClient, allowed []string) ([]string, string, error) {
	reg := s.registry
	if !remnaUUID.MatchString(reg.Squad) {
		return nil, "", errors.New("нет подтверждённой привязки System")
	}
	var own string
	for flow, m := range reg.Members {
		if m.Username != serviceName(flow) {
			return nil, "", errors.New("проверьте владельца аккаунта System")
		}
		u, err := readSystemUser(ctx, rw, m.Username)
		if err != nil {
			return nil, "", fmt.Errorf("проверка System · %s: %w", m.Username, err)
		}
		if u.ID != m.UserID || !u.belongs(reg.Squad) {
			return nil, "", fmt.Errorf("изменилась привязка %s к System", m.Username)
		}
		if flow == s.flow {
			own = u.VlessUUID
		}
	}
	var sq struct {
		UUID, Name string
		Info       struct{ MembersCount *int }
		Inbounds   []struct{ UUID, Tag string }
	}
	if err := rw.call(ctx, "GET", "/internal-squads/"+reg.Squad, nil, &sq); err != nil {
		return nil, "", err
	}
	if sq.UUID != reg.Squad || sq.Name != flowconfig.SystemSquad || sq.Info.MembersCount == nil || *sq.Info.MembersCount != len(reg.Members) || sq.Inbounds == nil {
		return nil, "", errors.New("состав System изменён вне панели, проверьте участников сквада")
	}
	ids := []string{}
	for _, in := range sq.Inbounds {
		if !remnaUUID.MatchString(in.UUID) || !isTransitTag(in.Tag) || !slices.Contains(allowed, in.UUID) || slices.Contains(ids, in.UUID) {
			return nil, "", errors.New("в System обнаружен неподтверждённый вход")
		}
		ids = append(ids, in.UUID)
	}
	slices.Sort(ids)
	return ids, own, nil
}

// Compatibility with existing installations: leave an unmigrated dedicated
// pair intact. New pairs always use a project-owned System squad.
func inspectProjectTransit(ctx context.Context, rw *remnawaveClient, db *sql.DB, project, connection, flow string, refs []remnaSquadRef) (transitAccess, error) {
	a := transitAccess{name: serviceName(flow)}
	reg, err := flowstore.LoadSystem(ctx, db, project, connection)
	if err != nil {
		return a, err
	}
	var id string
	for _, ref := range refs {
		if ref.Name == a.name && reg.Members[flow].Username == "" {
			return inspectTransitAccess(ctx, rw, flow, refs)
		}
		if strings.EqualFold(strings.TrimSpace(ref.Name), flowconfig.SystemSquad) {
			if id != "" || ref.Name != flowconfig.SystemSquad || !remnaUUID.MatchString(ref.UUID) {
				return a, errors.New("неоднозначное имя сквада System")
			}
			id = ref.UUID
		}
	}
	if id != reg.Squad {
		return a, errors.New("сквад System не соответствует привязке этого проекта, автоматическое изменение отменено")
	}
	s := &systemAccess{db: db, registry: reg, flow: flow}
	a.system = s
	a.squad = id
	if id != "" {
		_, v, e := s.verify(ctx, rw, s.allowed())
		if e != nil {
			return a, e
		}
		if v != "" {
			a.vless = v
			return a, nil
		}
	}
	var unique bool
	if err = db.QueryRowContext(ctx, `select count(*)=1 from connection_bundles where project_id=$1 and left(id,8)=left($2,8)`, project, flow).Scan(&unique); err != nil || !unique {
		return a, errors.New("не удалось подтвердить уникального владельца аккаунта System")
	}
	if _, err = readSystemUser(ctx, rw, a.name); !errors.Is(err, errNoTransitUser) {
		if err != nil {
			return a, err
		}
		return a, errors.New("имя служебного пользователя занято, проверьте привязки System")
	}
	return a, nil
}

func (a *transitAccess) provisionSystem(ctx context.Context, rw *remnawaveClient) error {
	s := a.system
	reg := &s.registry
	if reg.Squad == "" {
		var created remnaSquadRef
		if err := rw.call(ctx, "POST", "/internal-squads", map[string]any{"name": flowconfig.SystemSquad, "inbounds": []string{}}, &created); err != nil {
			return err
		}
		if created.Name != flowconfig.SystemSquad || !remnaUUID.MatchString(created.UUID) {
			return errors.New("создание System не подтверждено")
		}
		if err := flowstore.BindSystem(ctx, s.db, reg.Project, reg.Connection, created.UUID); err != nil {
			return err
		}
		reg.Squad = created.UUID
		a.squad = created.UUID
	}
	if _, _, err := s.verify(ctx, rw, s.allowed()); err != nil {
		return err
	}
	if err := rw.call(ctx, "POST", "/users", map[string]any{"username": a.name, "activeInternalSquads": []string{reg.Squad}, "expireAt": "2099-01-01T00:00:00.000Z"}, nil); err != nil {
		return err
	}
	u, err := readSystemUser(ctx, rw, a.name)
	if err != nil {
		return err
	}
	if !u.belongs(reg.Squad) {
		return errors.New("пользователь не включён в System")
	}
	m := flowconfig.SystemMember{Flow: s.flow, Username: a.name, UserID: u.ID, Inbounds: []string{}}
	if err = flowstore.RecordSystem(ctx, s.db, *reg, m); err != nil {
		return err
	}
	reg.Members[s.flow] = m
	a.vless = u.VlessUUID
	return nil
}

// Add new access before switching the entry. Retire a superseded inbound
// only after the entry was verified and no other registered Flow uses it.
func (a *transitAccess) syncSystem(ctx context.Context, rw *remnawaveClient, needed []string, final bool) error {
	s := a.system
	previous := s.allowed()
	desired := s.union(s.flow, needed)
	allowed := slices.Concat(previous, desired)
	slices.Sort(allowed)
	allowed = slices.Compact(allowed)
	current, v, err := s.verify(ctx, rw, allowed)
	if err != nil {
		return err
	}
	if v == "" || v != a.vless {
		return errors.New("изменился служебный UUID System")
	}
	for _, id := range s.union(s.flow, nil) {
		if !slices.Contains(current, id) && !slices.Contains(needed, id) {
			return errors.New("в System отсутствует вход другого Flow")
		}
	}
	// Removing a Flow document does not necessarily remove its live
	// routes. Do not silently give detached accounts additional access.
	for _, m := range s.registry.Members {
		if m.Detached {
			for _, id := range desired {
				if !slices.Contains(current, id) {
					return fmt.Errorf("перед расширением System проверьте аккаунт без Flow %s", m.Username)
				}
			}
		}
	}
	want := desired
	// Keep other Flows' staged grants if the entry switch was interrupted.
	for key, m := range s.registry.Members {
		if key != s.flow {
			for _, id := range m.Pending {
				if slices.Contains(current, id) {
					want = append(want, id)
				}
			}
		}
	}
	slices.Sort(want)
	want = slices.Compact(want)
	if !final {
		want = slices.Concat(current, needed)
		slices.Sort(want)
		want = slices.Compact(want)
		s.required = slices.Clone(needed)
		m := s.registry.Members[s.flow]
		pending := slices.Clone(m.Pending)
		for _, id := range needed {
			if !slices.Contains(m.Inbounds, id) && !slices.Contains(pending, id) {
				pending = append(pending, id)
			}
		}
		if len(pending) > len(m.Pending) {
			m.Pending = pending
			if err = flowstore.RecordSystem(ctx, s.db, s.registry, m); err != nil {
				return err
			}
			s.registry.Members[s.flow] = m
		}
	}
	if !slices.Equal(current, want) {
		if err = rw.call(ctx, "PATCH", "/internal-squads", map[string]any{"uuid": a.squad, "inbounds": want}, nil); err != nil {
			return err
		}
		current, v, err = s.verify(ctx, rw, allowed)
		if err != nil {
			return err
		}
		if !slices.Equal(current, want) || v != a.vless {
			return errors.New("Remnawave не подтвердил состав System")
		}
	}
	if final {
		m := s.registry.Members[s.flow]
		m.Inbounds = slices.Clone(needed)
		m.Pending = nil
		if err = flowstore.RecordSystem(ctx, s.db, s.registry, m); err != nil {
			return err
		}
		s.registry.Members[s.flow] = m
	}
	return nil
}
