package franchise

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"
)

const gib = int64(1 << 30)

type keyState struct {
	ID, Limit int64
	Devices   int
	Until     time.Time
	Squads    []string
}
type updateKey struct{ Before, After keyState }
type keyAllocation struct {
	Extra int
	Keys  map[string]updateKey
}
type snapshot struct {
	Extra int
	Keys  map[string]account
}

func state(a account) keyState {
	k := keyState{ID: a.ID, Until: a.ExpireAt, Devices: a.HWIDDeviceLimit, Limit: a.TrafficLimitBytes}
	for _, g := range a.ActiveInternalSquads {
		k.Squads = append(k.Squads, g.ID)
	}
	sort.Strings(k.Squads)
	return k
}
func (k keyState) matches(a account) bool {
	b := state(a)
	return (k.ID == 0 || k.ID == b.ID) && k.Until.Equal(b.Until) && k.Devices == b.Devices && k.Limit == b.Limit && slices.Equal(k.Squads, b.Squads)
}
func usable(a account) bool {
	return a.Status == "ACTIVE" || a.Status == "LIMITED" || a.Status == "EXPIRED"
}
func (s Service) snapshot(ctx context.Context, r remote, o order) (snapshot, error) {
	var v snapshot
	v.Keys = map[string]account{}
	if e := s.DB.QueryRowContext(ctx, "SELECT extra_seats FROM franchise_clients WHERE service=$1 AND chat=$2", o.Service, o.Chat).Scan(&v.Extra); e != nil {
		return v, ErrUnavailable
	}
	rows, e := s.DB.QueryContext(ctx, "SELECT slot,remote_id FROM franchise_access WHERE service=$1 AND chat=$2", o.Service, o.Chat)
	if e != nil {
		return v, ErrUnavailable
	}
	seen := map[string]int64{}
	for rows.Next() {
		var slot string
		var id int64
		if e = rows.Scan(&slot, &id); e != nil {
			rows.Close()
			return v, e
		}
		seen[slot] = id
	}
	if e = rows.Close(); e != nil {
		return v, e
	}
	if rows.Err() != nil {
		return v, rows.Err()
	}
	for _, slot := range []string{"main", "wl"} {
		if seen[slot] == 0 {
			continue
		}
		a, e := r.lookup(ctx, o.Service, o.Chat, slot, o.Live)
		if e != nil || a.ID != seen[slot] {
			return v, errRemote
		}
		v.Keys[slot] = a
	}
	return v, nil
}

var errInactive = errors.New("У выбранного ключа закончился срок или доступ приостановлен. Проверьте подписку.")
var errSeats = errors.New("Проверьте доступные места. Уменьшение действующего лимита или превышение максимума требует сверки.")
var errQuota = errors.New("Объём трафика требует сверки. Проверьте квоту и период сброса в Remnawave.")

// Remnawave keeps the usage counter on a NO_RESET key. Carry unused bytes
// forward and cover any overrun so the entire new pack is available.
func quotaAfter(a account, gb int) (int64, error) {
	if gb == 0 {
		return 0, nil
	}
	if gb < 0 || gb > 100000 || a.TrafficLimitBytes < 0 || a.TrafficLimitStrategy != "" && a.TrafficLimitStrategy != "NO_RESET" {
		return 0, errQuota
	}
	previous := a.TrafficLimitBytes
	if a.UserTraffic != nil {
		previous = max(previous, a.UserTraffic.UsedTrafficBytes)
	}
	added := int64(gb) * gib
	if previous > 100000*gib-added {
		return 0, errQuota
	}
	return previous + added, nil
}

func allocate(v snapshot, p Plan, q purchase, now time.Time) (keyAllocation, error) {
	out := keyAllocation{Extra: v.Extra + q.Seats, Keys: map[string]updateKey{}}
	base := v.Keys["main"]
	if q.Kind != renew && (base.ID == 0 || !usable(base) || !base.ExpireAt.After(now)) {
		return out, errInactive
	}
	until := now.UTC()
	if base.ExpireAt.After(until) {
		until = base.ExpireAt
	}
	until = until.AddDate(0, 0, p.Days).Truncate(time.Millisecond)
	for _, slot := range []string{"main", "wl"} {
		a := v.Keys[slot]
		before := state(a)
		after := before
		if q.Kind == traffic && slot == "main" {
			continue
		}
		has := a.ID != 0
		active := has && a.ExpireAt.After(now)
		if q.Kind == renew && slot == "wl" && len(p.Extra) == 0 {
			continue
		}
		if q.Kind == seats && !active {
			continue
		}
		if has && !usable(a) {
			return out, errInactive
		}
		switch q.Kind {
		case traffic:
			if !has && len(p.Extra) > 0 && q.GB > 0 && base.HWIDDeviceLimit > 0 {
				if base.TrafficLimitBytes > 0 && base.Status == "LIMITED" {
					return out, errInactive
				}
				for _, g := range p.Extra {
					if slices.Contains(state(base).Squads, g) {
						return out, ErrConflict
					}
				}
				after.Squads = slices.Clone(p.Extra)
				sort.Strings(after.Squads)
				after.Until = base.ExpireAt
				after.Devices = base.HWIDDeviceLimit
				limit, err := quotaAfter(a, q.GB)
				if err != nil {
					return out, err
				}
				after.Limit = limit
				break
			}
			if !active || a.TrafficLimitBytes <= 0 || q.GB <= 0 {
				return out, errQuota
			}
			limit, err := quotaAfter(a, q.GB)
			if err != nil {
				return out, err
			}
			after.Limit = limit
		case seats:
			if before.Devices <= 0 {
				return out, errSeats
			}
			after.Devices += q.Seats
		case renew:
			after.Squads = slices.Clone(p.Squads)
			gb := p.GB
			if slot == "wl" {
				after.Squads = slices.Clone(p.Extra)
				gb = p.ExtraGB
				if active && before.Limit == 0 && gb > 0 {
					return out, errQuota
				}
			}
			limit, err := quotaAfter(a, gb)
			if err != nil {
				return out, err
			}
			after.Limit = limit
			sort.Strings(after.Squads)
			after.Devices = p.Devices + out.Extra
			// Cap the effective limit only. Already paid seats become usable
			// again on a smaller plan. Never bill for an unusable new seat.
			if q.Seats == 0 && q.Max > 0 && p.Devices <= q.Max {
				after.Devices = min(after.Devices, q.Max)
			}
			after.Until = until
			if before.Until.After(until) {
				after.Until = before.Until
			}
			if active && (before.Devices <= 0 || before.Devices > after.Devices) {
				return out, errSeats
			}
		default:
			return out, ErrConflict
		}
		if q.Max > 0 && after.Devices > q.Max && q.Kind != traffic || after.Devices > 100 {
			return out, errSeats
		}
		if (slot == "wl" && after.Limit > 0 && a.TrafficLimitStrategy != "" && a.TrafficLimitStrategy != "NO_RESET") || after.Limit < 0 || after.Limit > 100000*gib {
			return out, errQuota
		}
		if len(after.Squads) == 0 {
			return out, ErrConflict
		}
		out.Keys[slot] = updateKey{before, after}
	}
	return out, nil
}

// Re-read before any write. A timeout after a successful PATCH must converge
// on the recorded absolute target even if the second key has not been touched.
func (r remote) applyKey(ctx context.Context, o order, slot string, k updateKey) (account, error) {
	a, e := r.lookup(ctx, o.Service, o.Chat, slot, o.Live)
	if e != nil && (!errors.Is(e, errMissing) || k.Before.ID != 0) {
		return a, errRemote
	}
	if e == nil {
		if !usable(a) {
			return a, errInactive
		}
		if k.After.matches(a) {
			if a.Status == "ACTIVE" || o.Purchase.Kind == seats && a.Status == "LIMITED" {
				return a, nil
			}
			// The quota may be visible before the status change. Reapply only the
			// status if the key still has traffic, never add a second pack.
			if a.Status != "LIMITED" || k.After.Limit > 0 && a.UserTraffic != nil && a.UserTraffic.UsedTrafficBytes >= k.After.Limit {
				return a, errRemote
			}
			_ = r.call(ctx, "PATCH", "/users", obj{"id": a.ID, "status": "ACTIVE"}, nil)
			a, e = r.lookup(ctx, o.Service, o.Chat, slot, o.Live)
			if e != nil || !k.After.matches(a) || a.Status != "ACTIVE" || link(a, o.Live) == "" {
				return account{}, errRemote
			}
			return a, nil
		}
		if k.Before.ID == 0 || !k.Before.matches(a) {
			return a, ErrConflict
		}
	}
	body := obj{}
	method := "PATCH"
	if e != nil {
		method = "POST"
		body["username"] = userName(o.Service, o.Chat, slot)
		if slot == "wl" || k.After.Limit > 0 {
			body["trafficLimitStrategy"] = "NO_RESET"
		}
	} else {
		body["id"] = a.ID
	}
	if o.Purchase.Kind == renew || k.Before.ID == 0 {
		body["expireAt"] = k.After.Until.UTC()
		body["activeInternalSquads"] = k.After.Squads
		body["externalSquadUuid"] = o.Live.External
		body["telegramId"] = o.Chat
		body["status"] = "ACTIVE"
	}
	if o.Purchase.Kind != traffic || k.Before.ID == 0 {
		body["hwidDeviceLimit"] = k.After.Devices
	}
	if o.Purchase.Kind != seats {
		body["trafficLimitBytes"] = k.After.Limit
		if a.Status == "LIMITED" {
			body["status"] = "ACTIVE"
		}
	}
	_ = r.call(ctx, method, "/users", body, nil)
	a, e = r.lookup(ctx, o.Service, o.Chat, slot, o.Live)
	if e != nil || !k.After.matches(a) || link(a, o.Live) == "" || a.Status != "ACTIVE" && !(o.Purchase.Kind == seats && a.Status == "LIMITED") {
		return account{}, errRemote
	}
	return a, nil
}
func (s Service) fulfilPurchase(ctx context.Context, o order, r remote) error {
	// Shop, Telegram and trial renewals use the same persisted before/after
	// states as cabinet purchases. A retry never recalculates a quota.
	shop := o.Purchase == nil
	if shop {
		o.Purchase = &purchase{Kind: renew}
		if o.Live.cabinet() {
			o.Purchase.Max = o.Live.Cabinet.MaxDevices
		}
	}
	var raw []byte
	if e := s.DB.QueryRowContext(ctx, "SELECT allocation,target FROM franchise_orders WHERE id=$1 AND status='paid'", o.ID).Scan(&raw, &o.Target); e != nil {
		return ErrUnavailable
	}
	if raw == nil {
		v, e := s.snapshot(ctx, r, o)
		if e != nil {
			return e
		}
		if shop && o.Target.Valid {
			// Older versions saved only an expiry and could crash between creating
			// the key and recording its ID locally.
			for _, slot := range []string{"main", "wl"} {
				if v.Keys[slot].ID != 0 || slot == "wl" && len(o.Plan.Extra) == 0 {
					continue
				}
				a, err := r.lookup(ctx, o.Service, o.Chat, slot, o.Live)
				if err == nil {
					v.Keys[slot] = a
				} else if !errors.Is(err, errMissing) {
					return err
				}
			}
		}
		allocation, e := allocate(v, o.Plan, *o.Purchase, time.Now())
		if e != nil {
			return e
		}
		var target any
		if shop {
			target = allocation.Keys["main"].After.Until
			if o.Target.Valid {
				for slot, k := range allocation.Keys {
					if k.Before.Until.After(o.Target.Time) {
						return ErrConflict
					}
					k.After.Until = o.Target.Time
					// A pre-upgrade PATCH with this expiry already applied the old
					// absolute quota. Do not credit another pack on recovery.
					if k.Before.Until.Equal(o.Target.Time) && v.Keys[slot].Status == "ACTIVE" {
						k.After.Limit = k.Before.Limit
					}
					allocation.Keys[slot] = k
				}
			}
		}
		if e = s.DB.QueryRowContext(ctx, "UPDATE franchise_orders SET allocation=coalesce(allocation,$2),target=coalesce(target,$3) WHERE id=$1 AND status='paid' RETURNING allocation", o.ID, Encode(allocation), target).Scan(&raw); e != nil {
			return ErrUnavailable
		}
	}
	var goal keyAllocation
	if json.Unmarshal(raw, &goal) != nil || len(goal.Keys) == 0 {
		return ErrUnavailable
	}
	for _, slot := range []string{"main", "wl"} {
		k, ok := goal.Keys[slot]
		if !ok {
			continue
		}
		a, e := r.applyKey(ctx, o, slot, k)
		if e != nil {
			return fmt.Errorf("%s: %w", slot, e)
		}
		var id int64
		if e = s.DB.QueryRowContext(ctx, `INSERT INTO franchise_access(service,chat,slot,remote_id,expires) VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(service,chat,slot) DO UPDATE SET expires=$5 WHERE franchise_access.remote_id=$4 RETURNING remote_id`, o.Service, o.Chat, slot, a.ID, a.ExpireAt).Scan(&id); e != nil {
			return ErrUnavailable
		}
	}
	return nil
}
