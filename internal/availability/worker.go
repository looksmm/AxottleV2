package availability

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2/internal/healthpolicy"
)

type Worker struct {
	DB   *sql.DB
	Wake func(string)
}

func (w Worker) Start(ctx context.Context) {
	go func() {
		ready := false
		var cleanup time.Time
		for ctx.Err() == nil {
			if !ready {
				_, err := w.DB.ExecContext(ctx, schema)
				ready = err == nil
				if !ready {
					log.Print("availability: storage unavailable")
				}
			}
			if ready {
				if err := w.tick(ctx, &cleanup); err != nil && ctx.Err() == nil {
					log.Printf("availability: check deferred (%T)", err)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}()
}

func (w Worker) tick(ctx context.Context, cleanup *time.Time) error {
	tx, e := w.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var locked bool
	if e = tx.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock(781624589741)").Scan(&locked); e != nil || !locked {
		return e
	}
	p, rev, e := healthpolicy.Load(ctx, tx)
	if e != nil {
		return e
	}
	if time.Since(*cleanup) >= time.Hour {
		_, e = w.DB.ExecContext(ctx, `DELETE FROM axottle_path_history WHERE ts<extract(epoch from now())::bigint-$1::bigint`, p.History*86400)
		if e != nil {
			return e
		}
		_, e = w.DB.ExecContext(ctx, `DELETE FROM agent_tasks WHERE kind='availability.check' AND created_by='axottle-availability' AND finished_at<now()-interval '1 day'`)
		if e != nil {
			return e
		}
		_, e = w.DB.ExecContext(ctx, `DELETE FROM system_settings s WHERE s.key LIKE 'availability.v1.%' AND NOT EXISTS (SELECT FROM nodes n WHERE 'availability.v1.'||n.id=s.key AND `+managed+`)`)
		if e != nil {
			return e
		}
		*cleanup = time.Now()
	}
	_, e = w.DB.ExecContext(ctx, `UPDATE agent_tasks SET status='canceled',finished_at=now(),updated_at=now() WHERE kind='availability.check' AND created_by='axottle-availability' AND status IN ('leased','pending','running') AND created_at<now()-interval '90 seconds'`)
	if e != nil || !p.Scheduler {
		return e
	}
	rows, e := tx.QueryContext(ctx, "SELECT DISTINCT n.project_id FROM nodes n WHERE n.project_id<>'' AND "+managed)
	if e != nil {
		return e
	}
	var projects []string
	for rows.Next() {
		var pid string
		if e = rows.Scan(&pid); e != nil {
			rows.Close()
			return e
		}
		projects = append(projects, pid)
	}
	rows.Close()
	if e = rows.Err(); e != nil {
		return e
	}
	for _, pid := range projects {
		if err := w.round(ctx, pid, p, rev); err != nil {
			e = err
		}
	}
	return e
}

func (w Worker) run(ctx context.Context, n Node, q Request) (Result, bool) {
	var res Result
	if !n.Capable || !n.Live || n.Paused {
		return res, false
	}
	deadline := 18
	if q.Socket != nil {
		deadline = 7
	}
	ctx, stop := context.WithTimeout(ctx, time.Duration(deadline)*time.Second)
	defer stop()
	var key [12]byte
	rand.Read(key[:])
	id := "tk_" + hex.EncodeToString(key[:])
	q.Expires = time.Now().Unix() + int64(deadline)
	raw, _ := json.Marshal(struct {
		Request
		Expected string `json:"axottle_expected_agent_id"`
	}{q, n.Agent})
	r, e := w.DB.ExecContext(ctx, `INSERT INTO agent_tasks(id,node_id,agent_id,kind,payload_json,created_by)
 SELECT $1,n.id,a.id,'availability.check',$2,'axottle-availability'
 FROM nodes n JOIN agents a ON a.node_id=n.id
 WHERE n.id=$3 AND a.id=$4 AND n.project_id=$5 AND `+managed+` AND NOT `+suspended+`
 AND a.status='online' AND a.last_heartbeat_at>now()-interval '2 minutes'
 AND NOT EXISTS(SELECT FROM agent_tasks t WHERE t.node_id=n.id AND t.status IN ('pending','running','leased'))`,
		id, raw, n.ID, n.Agent, n.State.Project)
	if e != nil {
		return res, false
	}
	if count, _ := r.RowsAffected(); count == 0 {
		return res, false
	}
	if w.Wake != nil {
		w.Wake(n.ID)
	}
	timer := time.NewTicker(400 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return res, false
		case <-timer.C:
		}
		var data []byte
		var state string
		err := w.DB.QueryRowContext(ctx, `SELECT status,result_json FROM agent_tasks WHERE id=$1 AND node_id=$2 AND agent_id=$3 AND created_by='axottle-availability' AND kind='availability.check'`, id, n.ID, n.Agent).Scan(&state, &data)
		if err != nil {
			return res, false
		}
		switch state {
		case "pending", "running", "leased":
			continue
		case "succeeded":
			if json.Unmarshal(data, &res) == nil {
				return res, true
			}
		}
		return res, false
	}
}

func (w Worker) receiver(ctx context.Context, n Node) inspect {
	return func(o Observation) <-chan string {
		reply := make(chan string, 1)
		go func() {
			c, e := netip.ParseAddrPort(o.Client)
			if e == nil && public(c.Addr()) && c.Port() >= 1024 {
				r, ok := w.run(ctx, n, Request{Socket: &o})
				if ok && (r.Evidence == "zero" || r.Evidence == "received") {
					reply <- r.Evidence
					return
				}
			}
			reply <- "unknown"
		}()
		return reply
	}
}

func (w Worker) round(ctx context.Context, pid string, p healthpolicy.Policy, rev string) error {
	list, e := Inventory(ctx, w.DB, pid)
	if e != nil {
		return e
	}
	paths, e := routes(ctx, w.DB, pid, p)
	if e != nil {
		return e
	}
	now := time.Now().Unix()
	peers := map[string]string{}
	changes := make([][]Event, len(list))
	for i, n := range list {
		if !n.Paused && n.Relay == nil {
			peers[n.ID] = n.Name
		}
		if r, ok := paths[n.ID]; ok && !n.Paused && n.State.add("xray", r, p) {
			changes[i] = append(changes[i], Event{"xray", n.State.Sources["xray"]})
		}
	}
	var mu sync.Mutex
	record := func(i int, source string, s Sample) {
		mu.Lock()
		defer mu.Unlock()
		r := Reading{Sample: s, At: now, Total: 1}
		if relay := list[i].Relay; relay != nil {
			r.Revision = fmt.Sprintf("relay:%d", relay.Generation)
		}
		if s.Code == "ok" {
			r.OK = 1
		}
		if s.Code == "unknown" || s.Code == "unsupported" {
			r.Total = 0
		}
		if list[i].State.add(source, r, p) {
			changes[i] = append(changes[i], Event{source, list[i].State.Sources[source]})
		}
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, n := range list {
		if n.Paused || !n.Valid() || !p.Front {
			continue
		}
		prev := n.State.Sources["core"]
		if now-prev.At < int64(p.FrontEvery) {
			continue
		}
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			var receiver inspect
			if n.Relay == nil && p.Pair && n.Capable && n.Live && (prev.Code == "tls_timeout" || prev.Code == "tls") && prev.Failed >= p.Failures-1 {
				receiver = w.receiver(ctx, n)
			}
			record(i, "core", n.CheckFront(ctx, receiver))
		})
	}
	wg.Wait()
	// Bound fan-out even on large installations. Rotate start positions so
	// busy agents can catch up without starving the later nodes in the list.
	type job struct {
		source  Node
		ids     []int
		targets []Target
	}
	var jobs []job
	for _, n := range list {
		if !p.Peers || !n.peerEligible() || !n.Capable || !n.Live {
			continue
		}
		j := job{source: n}
		seen := map[string]bool{}
		for offset := range list {
			i := (offset + n.State.Next) % len(list)
			other := list[i]
			if !other.peerEligible() || other.ID == n.ID || other.IP == n.IP || !other.Valid() || seen[other.IP] || now-other.State.Sources[n.ID].At < int64(p.PeerEvery) {
				continue
			}
			j.ids = append(j.ids, i)
			j.targets = append(j.targets, other.Target)
			seen[other.IP] = true
			if len(j.ids) == 8 {
				break
			}
		}
		if len(j.ids) > 0 {
			jobs = append(jobs, j)
		}
	}
	for _, j := range jobs {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			res, ok := w.run(ctx, j.source, Request{Targets: j.targets})
			if !ok || len(res.Samples) != len(j.ids) {
				return
			}
			for k, i := range j.ids {
				s := res.Samples[k]
				if !s.valid() {
					continue
				}
				record(i, j.source.ID, s)
			}
		})
	}
	wg.Wait()
	for i, n := range list {
		if n.Paused {
			continue
		}
		before := n.State.Signal
		old := len(n.State.Sources)
		n.State.summarize(now, p, peers)
		if n.State.Signal == before && len(changes[i]) == 0 && old == len(n.State.Sources) && time.Since(n.Updated) < time.Minute {
			continue
		}
		if len(list) > 9 {
			n.State.Next = (n.State.Next + 8) % len(list)
		}
		if err := save(ctx, w.DB, n, changes[i], rev); err != nil {
			e = errors.Join(e, err)
		}
	}
	return e
}
func (s Sample) valid() bool {
	if s.Client != "" || s.Evidence != "" || !slices.Contains([]string{"dns", "dns_mismatch", "tcp", "tls", "tls_timeout", "certificate", "http", "ok"}, s.Code) {
		return false
	}
	for _, n := range []int{s.DNS, s.TCP, s.TLS, s.Elapsed, s.Read, s.Sent} {
		if n < 0 || n > 1048576 {
			return false
		}
	}
	return s.HTTP >= 0 && s.HTTP < 600 && (s.Code != "ok" || s.TCP > 0 && s.TLS > 0 && s.HTTP >= 200 && s.HTTP < 500)
}
