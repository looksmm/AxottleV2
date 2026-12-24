package franchise

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"time"
)

func deviceHookKey(id string) string { return "franchise:device-hook:" + id }

// The event only wakes the scanner. Neither recipients nor device details
// come from the request. Multiple bots can share one Remnawave connection.
func (s Service) DeviceWebhook(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	sig, err := hex.DecodeString(r.Header.Get("X-Remnawave-Signature"))
	if err != nil || len(sig) != sha256.Size || !idRE.MatchString(id) || s.Vault == nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	key, _, err := s.Vault.Get(ctx, deviceHookKey(id))
	if err != nil || len(key) == 0 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	mac := hmac.New(sha256.New, key)
	mac.Write(raw)
	if !hmac.Equal(mac.Sum(nil), sig) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	var event struct{ Event string }
	if json.Unmarshal(raw, &event) != nil || event.Event == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(event.Event, "user_hwid_devices.") {
		_, err = s.DB.ExecContext(ctx, `UPDATE franchise_services f SET devices_due=now() FROM franchise_services src
 WHERE src.id=$1 AND src.device_hook AND src.deletion IS NULL AND f.running AND f.deletion IS NULL
 AND src.project_id=f.project_id AND src.live->>'Connection'=f.live->>'Connection' AND f.devices_due>now()`, id)
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// Offset pages can overlap or shrink as devices connect and disconnect.
// Additions can still be verified, but a missing row is not a disconnect
// until a stable pass or an individual check of both keys.
type inventory struct {
	devices  map[int64][]hwRecord
	unstable bool
}

func (r remote) deviceInventory(ctx context.Context) (inventory, error) {
	out := inventory{devices: map[int64][]hwRecord{}}
	seen := map[string]bool{}
	const maxDevices = 500000
	total := -1
	for start := 0; start < maxDevices; {
		var page struct {
			Devices []hwRecord
			Total   *int
		}
		if err := r.call(ctx, "GET", fmt.Sprintf("/hwid/devices?size=500&start=%d", start), nil, &page); err != nil {
			return inventory{}, err
		}
		if page.Total == nil || *page.Total < 0 || *page.Total > maxDevices || page.Devices == nil || len(page.Devices) > 500 {
			return inventory{}, errRemote
		}
		if total >= 0 && *page.Total != total {
			out.unstable = true
		}
		total = *page.Total
		next := start + len(page.Devices)
		if next > maxDevices || next > total && !out.unstable || next == start && start < total {
			return inventory{}, errRemote
		}
		for _, d := range page.Devices {
			if d.HWID == "" || d.UserID <= 0 {
				return inventory{}, errRemote
			}
			k := fmt.Sprintf("%d/%s", d.UserID, d.HWID)
			if seen[k] {
				out.unstable = true
				continue
			}
			seen[k] = true
			out.devices[d.UserID] = append(out.devices[d.UserID], d)
		}
		start = next
		if start >= total {
			return out, nil
		}
	}
	return inventory{}, errRemote
}

type deviceOwner struct {
	service  string
	chat     int64
	main, wl int64
	known    []byte
}

type deviceInfo struct{ Device, Slot string }

func (u deviceOwner) collect(devices map[int64][]hwRecord) map[string]deviceInfo {
	current := map[string]deviceInfo{}
	for _, item := range []struct {
		slot string
		id   int64
	}{{"main", u.main}, {"wl", u.wl}} {
		for _, d := range devices[item.id] {
			key := hash(fmt.Sprintf("%s/%d/%s", u.service, u.chat, d.HWID))
			if _, ok := current[key]; ok {
				continue
			}
			current[key] = deviceInfo{d.label(), item.slot}
		}
	}
	return current
}

// Bound extra reads across the entire connection. Never use a partial pair
// to establish a silent baseline or to forget a previously seen device.
type deviceChecks struct {
	remaining int
	deadline  time.Time
}

func (b *deviceChecks) read(ctx context.Context, r remote, u deviceOwner) (map[string]deviceInfo, bool) {
	if b.remaining == 0 || time.Now().After(b.deadline) {
		return nil, false
	}
	b.remaining--
	ctx, cancel := context.WithDeadline(ctx, b.deadline)
	defer cancel()
	devices := map[int64][]hwRecord{}
	for _, id := range []int64{u.main, u.wl} {
		if id == 0 {
			continue
		}
		list, err := r.devices(ctx, account{ID: id})
		if err != nil {
			return nil, false
		}
		devices[id] = list
	}
	return u.collect(devices), true
}

func (s Service) reconcileDevices(ctx context.Context, r remote, c Config, epoch int64, u deviceOwner, all inventory, checks *deviceChecks) error {
	var old []string
	if u.known != nil && json.Unmarshal(u.known, &old) != nil {
		return ErrUnavailable
	}
	current := u.collect(all.devices)
	if all.unstable && (u.known == nil || slices.ContainsFunc(old, func(key string) bool {
		_, found := current[key]
		return !found
	})) {
		if exact, ok := checks.read(ctx, r, u); ok {
			current = exact
		} else if u.known == nil {
			return nil
		} else {
			// Still deliver verified additions if a removal cannot be confirmed.
			for _, key := range old {
				if _, found := current[key]; !found {
					current[key] = deviceInfo{}
				}
			}
		}
	}
	keys := make([]string, 0, len(current))
	for key := range current {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if u.known != nil && slices.Equal(old, keys) {
		return nil
	}
	var added []deviceInfo
	verified := map[string]bool{}
	for _, key := range keys {
		if _, ok := slices.BinarySearch(old, key); u.known == nil || ok {
			continue
		}
		d := current[key]
		if !verified[d.Slot] {
			a, err := r.lookup(ctx, u.service, u.chat, d.Slot, c)
			id := u.main
			if d.Slot == "wl" {
				id = u.wl
			}
			if err != nil || a.ID != id || !usable(a) {
				return errRemote
			}
			verified[d.Slot] = true
		}
		added = append(added, d)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Compare the old inventory and bindings again under the customer lock.
	res, err := tx.ExecContext(ctx, `UPDATE franchise_clients c SET known_devices=$4
 FROM franchise_services f WHERE c.service=$1 AND c.chat=$2 AND c.known_devices IS NOT DISTINCT FROM $3::jsonb
 AND f.id=c.service AND f.running AND f.deletion IS NULL AND f.published=$5
 AND (SELECT a.remote_id FROM franchise_access a WHERE a.service=c.service AND a.chat=c.chat AND a.slot='main')=$6
 AND coalesce((SELECT a.remote_id FROM franchise_access a WHERE a.service=c.service AND a.chat=c.chat AND a.slot='wl'),0)=$7`, u.service, u.chat, u.known, Encode(keys), epoch, u.main, u.wl)
	if err != nil {
		return err
	}
	if count, _ := res.RowsAffected(); count == 0 {
		return nil
	}
	for _, d := range added {
		if _, err = tx.ExecContext(ctx, `INSERT INTO franchise_notices(service,chat,kind,source,data) VALUES($1,$2,'device',$3,$4)`, u.service, u.chat, uid(), Encode(d)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s Service) scanDevices(ctx context.Context) (bool, error) {
	// Fetch one inventory per project connection, even with multiple franchises.
	rows, err := s.DB.QueryContext(ctx, `WITH next AS (
 SELECT project_id,live->>'Connection' AS conn FROM franchise_services f
 WHERE f.running AND f.deletion IS NULL AND f.devices_due<=now() AND f.live->>'Connection'<>''
 AND EXISTS(SELECT FROM franchise_access a WHERE a.service=f.id AND a.slot='main' AND a.expires>now())
 ORDER BY f.devices_due LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE franchise_services f SET devices_due=now()+CASE WHEN EXISTS(
 SELECT FROM franchise_services src WHERE src.project_id=n.project_id AND src.live->>'Connection'=n.conn
 AND src.device_hook AND src.deletion IS NULL) THEN interval '5 minutes' ELSE interval '30 seconds' END
 FROM next n WHERE f.project_id=n.project_id AND f.live->>'Connection'=n.conn AND f.running AND f.deletion IS NULL
 RETURNING f.id,f.project_id,f.live,f.published`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	type bot struct {
		id, pid string
		c       Config
		epoch   int64
	}
	var bots []bot
	for rows.Next() {
		var b bot
		var raw []byte
		if err = rows.Scan(&b.id, &b.pid, &raw, &b.epoch); err != nil {
			return false, err
		}
		if json.Unmarshal(raw, &b.c) != nil {
			return false, ErrUnavailable
		}
		bots = append(bots, b)
	}
	if rows.Err() != nil || len(bots) == 0 {
		return false, rows.Err()
	}
	r, err := s.remna(ctx, bots[0].pid, bots[0].c.Connection)
	if err != nil {
		return true, err
	}
	all, err := r.deviceInventory(ctx)
	if err != nil {
		return true, err
	}
	// Rotate candidates so one group of unavailable accounts cannot take
	// every check on a busy connection.
	checks := deviceChecks{remaining: 32, deadline: time.Now().Add(10 * time.Second)}
	if all.unstable {
		rand.Shuffle(len(bots), func(i, j int) { bots[i], bots[j] = bots[j], bots[i] })
	}
	var last error
	for _, b := range bots {
		clients, err := s.DB.QueryContext(ctx, `SELECT c.chat,c.known_devices,a.remote_id,coalesce(w.remote_id,0)
 FROM franchise_clients c JOIN franchise_access a USING(service,chat)
 LEFT JOIN franchise_access w ON w.service=c.service AND w.chat=c.chat AND w.slot='wl'
 WHERE c.service=$1 AND a.slot='main' AND a.expires>now()`, b.id)
		if err != nil {
			return true, err
		}
		var owners []deviceOwner
		for clients.Next() {
			u := deviceOwner{service: b.id}
			if err = clients.Scan(&u.chat, &u.known, &u.main, &u.wl); err != nil {
				clients.Close()
				return true, err
			}
			owners = append(owners, u)
		}
		if err = clients.Close(); err != nil {
			return true, err
		}
		if err = clients.Err(); err != nil {
			return true, err
		}
		// Release the connection before remote lookups and per-client writes.
		if all.unstable {
			rand.Shuffle(len(owners), func(i, j int) { owners[i], owners[j] = owners[j], owners[i] })
		}
		for _, u := range owners {
			if err = s.reconcileDevices(ctx, r, b.c, b.epoch, u, all, &checks); err != nil {
				last = err
			}
		}
	}
	return true, last
}

func (s Service) deviceLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		op, cancel := context.WithTimeout(ctx, 45*time.Second)
		_, err := s.scanDevices(op)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Print("franchises: device sync deferred")
		}
	}
}
