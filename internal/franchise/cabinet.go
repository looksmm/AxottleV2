package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

type keyInfo struct {
	Slot, Name, URL, Status string
	Until                   time.Time
	Devices                 int
	Used                    *int64
	Limit                   int64
}
type billInfo struct {
	Cancel                                          string `json:",omitempty"`
	ID, Name, Status, Currency, Provider, URL, Kind string
	Amount                                          int64
	Created                                         time.Time
	Expires                                         *time.Time
	Returned                                        int64
}

func (s Service) history(ctx context.Context, o owner) ([]billInfo, error) {
	const fields = `SELECT id,plan->>'Name',
 CASE WHEN cancel_requested AND status='invoiced' THEN 'cancelling' ELSE status END,
 currency,coalesce(provider,''),amount,created_at,coalesce(purchase->>'Kind','subscription'),
 CASE WHEN status='invoiced' AND NOT cancel_requested AND (expires_at IS NULL OR expires_at>now())
      THEN coalesce(invoice_url,'') ELSE '' END,expires_at,
 (SELECT coalesce(sum(amount),0) FROM franchise_reversals WHERE order_id=o.id), `
	const scope = ` FROM franchise_orders o WHERE service=$1 AND chat=$2`
	const page = ` ORDER BY (status IN ('creating','review','invoiced','paid','verify')) DESC,created_at DESC,id LIMIT 50`
	// Only guests need a request digest to establish cancellation rights.
	// Keep the gift lookup an equality on the indexed request column.
	const guest = fields + `coalesce(client_request,'')` + scope
	var rows *sql.Rows
	var e error
	switch {
	case o.Gift != "":
		rows, e = s.DB.QueryContext(ctx, guest+` AND client_request=$3`+page, o.Service, o.Chat, o.digestOf(o.Request))
	case o.Guest:
		rows, e = s.DB.QueryContext(ctx, guest+page, o.Service, o.Chat)
	default:
		rows, e = s.DB.QueryContext(ctx, fields+`''`+scope+page, o.Service, o.Chat)
	}
	if e != nil {
		return nil, ErrUnavailable
	}
	defer rows.Close()
	bills := []billInfo{}
	var digest string
	for rows.Next() {
		// Avoid reserving an entire page for a first purchase. Once
		// history grows, reserve the rest of the 50-row page only once.
		if len(bills) == 8 {
			bills = slices.Grow(bills, 50-len(bills))
		}
		bills = append(bills, billInfo{})
		v := &bills[len(bills)-1]
		if rows.Scan(&v.ID, &v.Name, &v.Status, &v.Currency, &v.Provider, &v.Amount, &v.Created, &v.Kind, &v.URL, &v.Expires, &v.Returned, &digest) != nil {
			return nil, ErrUnavailable
		}
		if v.Status == "invoiced" && v.URL != "" && providerName(v.Provider) && o.canCancel(digest) {
			v.Cancel = hash("cancel/" + v.ID)
		}
		if o.Guest && len(v.ID) > 8 {
			v.ID = hash(v.ID)[:16] + v.ID[len(v.ID)-8:]
		}
		if v.URL != "" && !goodURL(v.URL) {
			v.URL = ""
		}
	}
	if rows.Err() != nil {
		return nil, ErrUnavailable
	}
	return bills, nil
}
func (s Service) accountAction(ctx context.Context, o owner, q accountRequest) (any, error) {
	c := o.Live
	switch q.Action {
	case "partner", "promoAdd", "promoRemove", "withdraw":
		return s.partnerCabinet(ctx, o, q)
	case "logout", "logoutAll":
		if _, e := s.DB.ExecContext(ctx, "DELETE FROM franchise_sessions WHERE service=$1 AND chat=$2 AND (digest=$3 OR $4)", o.Service, o.Chat, o.Session, q.Action == "logoutAll"); e != nil {
			return nil, ErrUnavailable
		}
		if q.Action == "logoutAll" {
			if _, e := s.DB.ExecContext(ctx, "DELETE FROM franchise_login WHERE service=$1 AND chat=$2", o.Service, o.Chat); e != nil {
				return nil, ErrUnavailable
			}
		}
		return obj{}, nil
	case "share", "unshare":
		return s.share(ctx, o, q.Action == "unshare")
	case "cancelInvoice":
		return s.requestCancellation(ctx, o, q.Order)
	case "poll":
		return s.history(ctx, o)
	case "trial":
		return s.startTrial(ctx, o)
	case "quote", "invoice":
		return s.orderCabinet(ctx, o, q.Selection, q.Action == "invoice")
	case "state", "refresh", "devices", "deleteDevice", "revoke":
	default:
		return nil, ErrAccess
	}
	r, e := s.remna(ctx, o.PID, c.Connection)
	if e != nil {
		return nil, e
	}
	snap, e := s.snapshot(ctx, r, o.order)
	if e != nil {
		return nil, e
	}
	if o.Opened != "" && keyProof(o.Live.Domain, snap.Keys[o.Opened]) != o.Access {
		return nil, ErrAccess
	}
	if q.Action == "devices" || q.Action == "deleteDevice" || q.Action == "revoke" {
		a, ok := snap.Keys[q.Slot]
		if !ok {
			return nil, ErrAccess
		}
		if o.Guest && (q.Action != "devices" || o.Opened != q.Slot || o.Gift != "") {
			return nil, ErrAccess
		}
		if q.Action == "revoke" {
			if _, e := r.rotateKey(ctx, o.Service, o.Chat, q.Slot, c, a, q.Current); e != nil {
				return nil, e
			}
			return obj{}, nil
		}
		if q.Action == "deleteDevice" {
			if e := r.removeDevice(ctx, a, q.Current, q.Device); e != nil {
				return nil, e
			}
			return obj{}, nil
		}
		devices, e := r.devices(ctx, a)
		if e != nil {
			return nil, e
		}
		list := []obj{}
		for _, d := range devices {
			entry := obj{"Name": d.label()}
			if !o.Guest {
				entry["Token"] = d.token(a)
			}
			list = append(list, entry)
		}
		out := obj{"Devices": list}
		if !o.Guest {
			out["Current"] = hash(a.ShortUUID)
		}
		return out, nil
	}
	info, e := s.site(ctx, c.Domain, c.External, false)
	if e != nil {
		return nil, e
	}
	for i := range info.Plans {
		for _, p := range c.Plans {
			if planID(p) == info.Plans[i].ID {
				info.Plans[i].ID = productID(p)
				break
			}
		}
	}
	if q.Action == "refresh" {
		if e := s.requestPaymentCheck(ctx, o); e != nil {
			return nil, e
		}
	}
	bills, e := s.history(ctx, o)
	if e != nil {
		return nil, e
	}
	keys := []keyInfo{}
	for _, slot := range []string{"main", "wl"} {
		a, ok := snap.Keys[slot]
		if !ok {
			continue
		}
		title := "Основная подписка"
		if slot == "wl" {
			title = c.extraName()
		}
		k := keyInfo{Slot: slot, Name: title, Devices: a.HWIDDeviceLimit, Limit: a.TrafficLimitBytes, Until: a.ExpireAt, Status: a.Status, URL: link(a, c)}
		if a.UserTraffic != nil {
			u := a.UserTraffic.UsedTrafficBytes
			k.Used = &u
		}
		if o.Guest && slot != o.Opened {
			k.URL = ""
			k.Used = nil
			if k.Limit > 0 {
				k.Limit = 1
			}
			if k.Status == "LIMITED" {
				k.Status = "ACTIVE"
			}
		}
		keys = append(keys, k)
	}
	var title string
	if e = s.DB.QueryRowContext(ctx, `SELECT coalesce((SELECT plan->>'Name' FROM franchise_orders WHERE service=$1 AND chat=$2 AND delivered IS NOT NULL AND coalesce(purchase->>'Kind','subscription')='subscription' ORDER BY delivered DESC LIMIT 1),'')`, o.Service, o.Chat).Scan(&title); e != nil {
		return nil, ErrUnavailable
	}
	var trial any
	if c.Trial != nil && len(keys) == 0 {
		var used bool
		if e = s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM franchise_orders WHERE service=$1 AND chat=$2 AND (currency='TRIAL' OR paid IS NOT NULL OR status NOT IN ('failed','pending','cancelled')))`, o.Service, o.Chat).Scan(&used); e != nil {
			return nil, ErrUnavailable
		}
		if !used {
			trial = obj{"Days": c.Trial.Days, "Devices": c.Trial.Devices, "GB": c.Trial.ExtraGB, "Extra": len(c.Trial.Extra) > 0}
		}
	}
	if o.Guest {
		info.Promos = false
		trial = nil
		title = ""
	}
	opts := *c.Cabinet
	opts.TrafficSquads = nil
	return obj{"Partner": o.isPartner(), "Guest": o.Guest, "Opened": o.Opened, "Gift": o.Gift != "", "HasExtra": len(c.addonSquads()) > 0 || snap.Keys["wl"].ID > 0, "Site": info, "Keys": keys, "Trial": trial, "Orders": bills, "Revision": o.Epoch, "ExtraSeats": snap.Extra, "Tariff": title, "Options": opts}, nil
}

func (s Service) startTrial(ctx context.Context, o owner) (any, error) {
	if o.Live.Trial == nil || o.Guest {
		return nil, ErrAccess
	}
	v, e := s.webMembership(ctx, o.Service, o.Chat, true)
	if e != nil {
		return nil, e
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer tx.Rollback()
	if !lockOwner(ctx, tx, o) || !v.current(ctx, tx, o.Service, o.Chat) {
		return nil, ErrConflict
	}
	res, e := tx.ExecContext(ctx, `INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid)
 SELECT $1,$2,$3,$4,0,'TRIAL','paid',now() WHERE NOT EXISTS(SELECT FROM franchise_orders WHERE service=$2 AND chat=$3 AND (currency='TRIAL' OR paid IS NOT NULL OR status NOT IN ('failed','pending','cancelled')))
 AND NOT EXISTS(SELECT FROM franchise_access WHERE service=$2 AND chat=$3) ON CONFLICT DO NOTHING`, uid(), o.Service, o.Chat, Encode(o.Live.Trial))
	if e != nil {
		return nil, ErrUnavailable
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, errors.New("Пробный период уже использован или есть открытый заказ.")
	}
	if tx.Commit() != nil {
		return nil, ErrUnavailable
	}
	return obj{}, nil
}

const registeredOwner = `SELECT 1 FROM franchise_services s JOIN franchise_sessions t ON t.service=s.id AND t.epoch=s.published
 WHERE s.id=$1 AND s.published=$2 AND s.running AND s.deletion IS NULL AND t.digest=$3 AND t.chat=$4 AND EXISTS(SELECT FROM franchise_clients WHERE service=s.id AND chat=$4 AND NOT banned)`

func lockOwner(ctx context.Context, tx *sql.Tx, o owner) bool {
	var n int
	if o.Guest {
		if o.Gift == "" && o.Access == "" {
			return false
		}
		return tx.QueryRowContext(ctx, `SELECT 1 FROM franchise_services s WHERE s.id=$1 AND s.published=$2 AND s.running AND s.deletion IS NULL AND EXISTS(SELECT FROM franchise_clients WHERE service=s.id AND chat=$4 AND NOT banned) AND ($3='' OR EXISTS(SELECT FROM franchise_gifts WHERE service=s.id AND digest=$3 AND chat=$4 AND epoch=s.published AND expires>now())) FOR UPDATE`, o.Service, o.Epoch, o.Gift, o.Chat).Scan(&n) == nil
	}
	return tx.QueryRowContext(ctx, registeredOwner+" FOR UPDATE OF s,t", o.Service, o.Epoch, o.Session, o.Chat).Scan(&n) == nil
}

var errOpenOrder = errors.New("Уже есть незавершённый заказ. Проверьте его состояние в платежах.")

func (s Service) orderCabinet(ctx context.Context, o owner, q selection, create bool) (any, error) {
	if q.Revision != o.Epoch || !providerName(q.Provider) || len(q.Request) != 32 || !idRE.MatchString(q.Request) || len(q.Promo) > 100 {
		return nil, ErrConflict
	}
	p, pick, e := o.Live.product(q)
	if e != nil {
		return nil, e
	}
	digest := o.digestOf(q.Request)
	if o.Guest {
		if q.Promo != "" {
			return nil, ErrAccess
		}
		o.Live.Business.Personal = nil
	}
	v, e := s.webMembership(ctx, o.Service, o.Chat, false)
	if e != nil {
		return nil, e
	}
	// Do remote reads before taking the billing lock. Recheck the revision and
	// unsettled orders under the lock. Never apply this quote as an entitlement.
	r, e := s.remna(ctx, o.PID, o.Live.Connection)
	if e != nil {
		return nil, e
	}
	snap, e := s.snapshot(ctx, r, o.order)
	if e != nil {
		return nil, e
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer tx.Rollback()
	if !lockOwner(ctx, tx, o) || !v.current(ctx, tx, o.Service, o.Chat) {
		return nil, ErrConflict
	}
	var result checkout
	var raw []byte
	e = tx.QueryRowContext(ctx, `SELECT id,status,amount,CASE WHEN NOT cancel_requested AND (expires_at IS NULL OR expires_at>now()) THEN coalesce(invoice_url,'') ELSE '' END,purchase FROM franchise_orders WHERE service=$1 AND chat=$2 AND client_request=$3`, o.Service, o.Chat, digest).Scan(&result.Order, &result.Status, &result.Amount, &result.URL, &raw)
	if e == nil {
		var old purchase
		if json.Unmarshal(raw, &old) != nil || old.Selection != pick.Selection || create && q.Amount != result.Amount {
			return nil, ErrConflict
		}
		if result.Status != "invoiced" || !goodURL(result.URL) {
			result.URL = ""
		}
		return result, nil
	}
	if e != sql.ErrNoRows {
		return nil, ErrUnavailable
	}
	var busy bool
	if tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM franchise_orders WHERE service=$1 AND chat=$2 AND status IN ('creating','review','invoiced','paid','verify'))`, o.Service, o.Chat).Scan(&busy) != nil {
		return nil, ErrUnavailable
	}
	if busy {
		if o.Gift != "" {
			return nil, errors.New("У владельца уже есть незавершённый заказ. Дождитесь его завершения.")
		}
		return nil, errOpenOrder
	}
	if e = o.verifyFunding(snap, p, pick); e != nil {
		return nil, e
	}
	if o.Guest && create {
		var attempts int
		if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM franchise_orders WHERE service=$1 AND chat=$2 AND created_at>now()-interval '10 minutes' AND currency='RUB'`, o.Service, o.Chat).Scan(&attempts); e != nil || attempts >= 5 {
			return nil, errors.New("Слишком много попыток. Повторите позже.")
		}
	}
	goal, e := allocate(snap, p, pick, time.Now())
	if e != nil {
		return nil, e
	}
	out, e := s.issueInvoice(ctx, tx, o.Service, o.Chat, o.Live, p, storeInput{Provider: q.Provider, Promo: q.Promo, Amount: q.Amount}, digest, &pick, create)
	if e != nil {
		return nil, e
	}
	if !create {
		var until time.Time
		if m, ok := goal.Keys["main"]; ok {
			until = m.After.Until
		} else {
			until = snap.Keys["main"].ExpireAt
		}
		return obj{"Amount": out.Amount, "Gross": p.Kopecks, "Until": until, "Status": "quote"}, nil
	}
	return out, nil
}
