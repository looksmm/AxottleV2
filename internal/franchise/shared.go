package franchise

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A browser opening a subscription can fund the bound account. Never turn
// knowledge of the import URL into an authenticated owner session.
func keyProof(domain string, a account) string {
	return fmt.Sprintf("%d.%s", a.ID, hash("cabinet/"+domain+"/"+a.ShortUUID))
}
func (s Service) authorize(ctx context.Context, o *owner, token string, q accountRequest) error {
	if q.Access == "" && q.Gift == "" {
		return s.session(ctx, o, token, q.Action)
	}
	if q.Access != "" && q.Gift != "" {
		return ErrAccess
	}
	if q.Gift != "" {
		if len(q.Gift) != 64 || !idRE.MatchString(q.Gift) {
			return ErrAccess
		}
		o.Gift = hash(q.Gift)
		if e := s.DB.QueryRowContext(ctx, `SELECT chat FROM franchise_gifts JOIN franchise_clients USING(service,chat) WHERE NOT banned AND service=$1 AND epoch=$2 AND digest=$3 AND expires>now()`, o.Service, o.Epoch, o.Gift).Scan(&o.Chat); e != nil {
			return ErrAccess
		}
	} else {
		id, proof, ok := strings.Cut(q.Access, ".")
		rid, e := strconv.ParseInt(id, 10, 64)
		if !ok || e != nil || rid < 1 || len(proof) != 64 {
			return ErrAccess
		}
		if e = s.DB.QueryRowContext(ctx, `SELECT chat,slot FROM franchise_access JOIN franchise_clients USING(service,chat) WHERE NOT banned AND service=$1 AND remote_id=$2`, o.Service, rid).Scan(&o.Chat, &o.Opened); e != nil {
			return ErrAccess
		}
		api, e := s.remna(ctx, o.PID, o.Live.Connection)
		if e != nil {
			return ErrUnavailable
		}
		a, e := api.lookup(ctx, o.Service, o.Chat, o.Opened, o.Live)
		if errors.Is(e, errRemote) {
			return ErrUnavailable
		}
		if e != nil || a.ID != rid || subtle.ConstantTimeCompare([]byte(q.Access), []byte(keyProof(o.Live.Domain, a))) != 1 {
			return ErrAccess
		}
		o.Access = q.Access
	}
	// A matching owner session can additionally cancel this subscriber's
	// invoice. Never grant device management or access to a second key.
	if token != "" && o.Access != "" {
		auth := *o
		o.ownerPayment = s.session(ctx, &auth, token, "poll") == nil && auth.Chat == o.Chat
	}
	o.Guest = true
	o.Request = q.Request
	if q.Action == "devices" && o.Opened != "" && q.Slot == o.Opened {
		return nil
	}
	switch q.Action {
	case "state", "refresh", "poll", "quote", "invoice", "cancelInvoice":
		return nil
	default:
		return ErrAccess
	}
}

func (s Service) share(ctx context.Context, o owner, revoke bool) (any, error) {
	if o.Guest || o.Session == "" {
		return nil, ErrAccess
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer tx.Rollback()
	if !lockOwner(ctx, tx, o) {
		return nil, ErrAccess
	}
	if revoke {
		_, e = tx.ExecContext(ctx, `DELETE FROM franchise_gifts WHERE service=$1 AND chat=$2`, o.Service, o.Chat)
		if e != nil || tx.Commit() != nil {
			return nil, ErrUnavailable
		}
		return obj{}, nil
	}
	raw := uid() + uid()
	var until time.Time
	e = tx.QueryRowContext(ctx, `INSERT INTO franchise_gifts(service,chat,digest,epoch,expires) SELECT $1,$2,$3,$4,now()+interval '24 hours' WHERE EXISTS (SELECT FROM franchise_access WHERE service=$1 AND chat=$2 AND slot='main')
 ON CONFLICT(service,chat) DO UPDATE SET digest=excluded.digest,expires=excluded.expires,epoch=excluded.epoch RETURNING expires`, o.Service, o.Chat, hash(raw), o.Epoch).Scan(&until)
	if e != nil || tx.Commit() != nil {
		return nil, ErrAccess
	}
	return obj{"URL": "https://" + o.Live.Domain + "/#gift=" + raw, "Until": until}, nil
}

func (o owner) digestOf(request string) string {
	if o.Guest {
		return hash("gift/" + o.Service + "/" + o.Gift + "/" + o.Access + "/" + request)
	}
	return hash("cabinet/" + request)
}
func sameSquads(a, b []string) bool {
	a = slices.Clone(a)
	b = slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// A package cannot choose between unrelated networks. Use the explicitly
// assigned add-on group or the common destination of the paid catalog.
func (c Config) addonSquads() []string {
	if !c.cabinet() {
		return nil
	}
	if len(c.Cabinet.TrafficSquads) > 0 {
		return c.Cabinet.TrafficSquads
	}
	var groups []string
	for _, p := range c.Plans {
		if len(p.Extra) == 0 || p.Kopecks == 0 {
			continue
		}
		if groups != nil && !sameSquads(groups, p.Extra) {
			return nil
		}
		groups = p.Extra
	}
	return groups
}
func (o owner) verifyFunding(s snapshot, p Plan, k purchase) error {
	if o.Opened != "" && keyProof(o.Live.Domain, s.Keys[o.Opened]) != o.Access {
		return ErrAccess
	}
	if !o.Guest {
		return nil
	}
	if s.Keys["main"].ID == 0 {
		return ErrAccess
	}
	if k.Kind != renew {
		return nil
	}
	for _, slot := range []string{"main", "wl"} {
		a := s.Keys[slot]
		if a.ID == 0 {
			continue
		}
		groups, cap := p.Squads, p.GB
		if slot == "wl" {
			// allocate leaves a separately purchased key untouched on renewal.
			if len(p.Extra) == 0 {
				continue
			}
			groups, cap = p.Extra, p.ExtraGB
		}
		if !sameSquads(state(a).Squads, groups) || cap > 0 && a.TrafficLimitBytes == 0 {
			return errors.New("Для смены условий подписки должен войти её владелец.")
		}
	}
	return nil
}
