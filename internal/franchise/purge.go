package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// DeleteInput deliberately has no paths, connection IDs or remote targets.
// They are always resolved within the selected project from server records.
type DeleteInput struct {
	ID, Project, Name, Digest string
	Revision                  int64
	Disconnect                bool
}
type DeletePreview struct {
	Name, Username, Digest                                          string
	Clients, Orders, Access, Active, Photos, History, Pages, Squads int
	Running                                                         bool
	Hosts, DNS, Preserved, Resources                                []string
}
type purgeJob struct {
	Preview     DeletePreview
	Allocations []allocation
	Zones       []zonePlan
}

var errPayment = errors.New("Сначала завершите проверку платежей, выдачу оплаченных подписок или возвратов.")
var errConfirm = errors.New("Введите точное название франшизы и подтвердите отключение её подписок.")
var errBusy = errors.New("Бот обрабатывает запрос. Повторите через несколько секунд.")

func (s Service) Delete(ctx context.Context, pid string, in DeleteInput, confirm bool) (DeletePreview, error) {
	var p DeletePreview
	if pid == "" || pid != in.Project || in.ID == "" || s.Vault == nil {
		return p, ErrAccess
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return p, ErrUnavailable
	}
	defer tx.Rollback()
	var stored, live []byte
	var revision int64
	var fault string
	q := `SELECT revision,draft->>'Name',username,running,live,deletion,fault FROM franchise_services WHERE project_id=$1 AND id=$2`
	if confirm {
		q += " FOR UPDATE NOWAIT"
	}
	e = tx.QueryRowContext(ctx, q, pid, in.ID).Scan(&revision, &p.Name, &p.Username, &p.Running, &live, &stored, &fault)
	if errors.Is(e, sql.ErrNoRows) {
		return p, ErrAccess
	}
	if e != nil {
		return p, errBusy
	}
	if revision != in.Revision {
		return p, ErrConflict
	}
	if confirm && in.Name != p.Name {
		return p, errConfirm
	}
	var job purgeJob
	if stored != nil {
		if fault != "" && json.Unmarshal(stored, &job) == nil {
			p = job.Preview
		} else {
			return p, ErrConflict
		}
	} else {
		var c Config
		if len(live) > 0 && json.Unmarshal(live, &c) != nil {
			return p, ErrUnavailable
		}
		var pending bool
		e = tx.QueryRowContext(ctx, `SELECT
   (SELECT count(*) FROM franchise_clients WHERE service=$1),
   (SELECT count(*) FROM franchise_orders WHERE service=$1),
   (SELECT count(*) FROM franchise_access WHERE service=$1),
   (SELECT count(*) FROM franchise_access WHERE service=$1 AND expires>now()),
   (SELECT count(*) FROM franchise_photos WHERE service=$1),
   (SELECT count(*) FROM franchise_history WHERE service=$1),
   EXISTS(SELECT FROM franchise_orders WHERE service=$1 AND (status IN ('verify','refund_check') OR status='paid' AND (currency='XTR' OR target IS NOT NULL)))`, in.ID).Scan(&p.Clients, &p.Orders, &p.Access, &p.Active, &p.Photos, &p.History, &pending)
		if e != nil {
			return p, ErrUnavailable
		}
		var ledger bool
		if tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM franchise_payouts WHERE service=$1) OR EXISTS(SELECT FROM franchise_orders o JOIN franchise_splits x ON x.order_id=o.id WHERE o.service=$1 AND (o.status IN ('closed','invoiced','creating','review','paid','verify','refund_check') OR o.delivered IS NOT NULL AND (o.currency='RUB' OR x.beneficiary>0)))`, in.ID).Scan(&ledger) != nil {
			return p, ErrUnavailable
		}
		if ledger {
			return p, errors.New("У франшизы есть счета или финансовая история. Приостановите её, чтобы сохранить расчёты.")
		}
		if pending {
			return p, errPayment
		}
		job.Preview = p
		if e = s.planResources(ctx, tx, pid, in.ID, c, &job); e != nil {
			return p, e
		}
		job.Preview.Digest = hash(string(Encode([]any{pid, in.ID, revision, job})))
		p = job.Preview
	}
	if !confirm {
		return p, nil
	}
	if in.Digest != p.Digest {
		return p, ErrConflict
	}
	if p.Access > 0 && !in.Disconnect {
		return p, errConfirm
	}
	if _, e = tx.ExecContext(ctx, `UPDATE franchise_services SET running=false,owner=NULL,lease_until=NULL,fault='',deletion=$2::jsonb,modified=now() WHERE id=$1`, in.ID, Encode(job)); e != nil {
		return p, ErrUnavailable
	}
	if _, e = tx.ExecContext(ctx, "DELETE FROM franchise_replies WHERE service=$1", in.ID); e != nil {
		return p, ErrUnavailable
	}
	if tx.Commit() != nil {
		return p, ErrUnavailable
	}
	return p, nil
}

func (s Service) planResources(ctx context.Context, tx *sql.Tx, pid, id string, c Config, j *purgeJob) error {
	p := &j.Preview
	rows, e := tx.QueryContext(ctx, "SELECT connection,squad,page FROM franchise_setup WHERE service=$1 AND (squad<>'' OR page<>'') ORDER BY connection", id)
	if e != nil {
		return ErrUnavailable
	}
	var allocations []allocation
	for rows.Next() {
		var a allocation
		if rows.Scan(&a.Connection, &a.Squad, &a.Page) != nil {
			rows.Close()
			return ErrUnavailable
		}
		a.Name = "FR_" + hash(id + "/" + a.Connection)[:14]
		allocations = append(allocations, a)
	}
	if rows.Err() != nil {
		return ErrUnavailable
	}
	for _, a := range allocations {
		r, e := s.remna(ctx, pid, a.Connection)
		if e != nil {
			return e
		}
		index, e := r.inventory(ctx)
		if e != nil {
			return e
		}
		members := 0
		if a.Connection == c.Connection && a.Squad == c.External {
			members = p.Access
		}
		if e = a.inspect(ctx, tx, id, index, members); errors.Is(e, errShared) {
			p.Preserved = append(p.Preserved, "Сквад и страница "+a.Name+" изменены или используются совместно")
			continue
		} else if e != nil {
			return e
		}
		if a.Squad != "" {
			p.Squads++
		}
		if a.Page != "" {
			p.Pages++
		}
		if a.Squad != "" || a.Page != "" {
			p.Resources = append(p.Resources, a.Name)
			j.Allocations = append(j.Allocations, a)
		}
	}
	if c.External != "" && p.Squads == 0 && len(p.Preserved) == 0 {
		p.Preserved = append(p.Preserved, "Внешний сквад, выбранный вручную или используемый совместно")
	}
	rows, e = tx.QueryContext(ctx, `SELECT substring(resource FROM 6),true FROM franchise_claims WHERE service=$1 AND resource LIKE 'host:%'
 UNION SELECT DISTINCT config->>'Domain',false FROM franchise_history WHERE service=$1 AND coalesce(config->>'Domain','')<>'' AND coalesce(config->>'External','')<>'' ORDER BY 1,2`, id)
	if e != nil {
		return ErrUnavailable
	}
	var hosts []string
	for rows.Next() {
		var host string
		var bound bool
		if rows.Scan(&host, &bound) != nil {
			rows.Close()
			return ErrUnavailable
		}
		hosts = append(hosts, host)
		if bound {
			p.Hosts = append(p.Hosts, host)
		}
	}
	if rows.Err() != nil {
		return ErrUnavailable
	}
	zs, e := zonesFor(pid, hosts)
	if e != nil {
		return e
	}
	for _, z := range zs {
		routes, e := z.cleanup(ctx, id, routePlan{})
		if e != nil {
			return e
		}
		if len(routes) == 0 {
			continue
		}
		j.Zones = append(j.Zones, zonePlan{z.Suffix, z.Control, z.Connection, routes})
		for _, v := range routes {
			found := false
			for _, h := range p.Hosts {
				if h == v.Host {
					found = true
					break
				}
			}
			if !found {
				p.Hosts = append(p.Hosts, v.Host)
			}
			if v.DNS {
				p.DNS = append(p.DNS, v.Host)
			}
		}
	}
	return nil
}

// One subscription or one resource at a time. Readback and the saved job
// make interruption, retries and a restart of Core safe. No new leases can
// be issued while a purge is pending, including after a partial failure.
func (s Service) purgeNext(parent context.Context) bool {
	ctx, cancel := context.WithTimeout(parent, 55*time.Second)
	defer cancel()
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return false
	}
	defer tx.Rollback()
	var pid, id string
	var raw, live []byte
	if tx.QueryRowContext(ctx, `SELECT project_id,id,deletion,live FROM franchise_services
 WHERE deletion IS NOT NULL AND NOT running AND fault='' ORDER BY modified,id LIMIT 1 FOR NO KEY UPDATE SKIP LOCKED`).Scan(&pid, &id, &raw, &live) != nil {
		return false
	}
	var job purgeJob
	var c Config
	if json.Unmarshal(raw, &job) != nil || len(live) > 0 && json.Unmarshal(live, &c) != nil {
		return false
	}
	more, e := s.removeAccess(ctx, tx, pid, id, c)
	if e == nil && !more && len(job.Allocations) > 0 {
		e = s.removeAllocation(ctx, tx, pid, id, job.Allocations[0])
		if e == nil {
			job.Allocations = job.Allocations[1:]
			more = true
		}
	} else if e == nil && !more && len(job.Zones) > 0 {
		z := &job.Zones[0]
		e = errRelease
		if len(z.Routes) > 0 {
			target := z.Routes[0]
			zones, err := zonesFor(pid, []string{target.Host})
			if err == nil {
				for _, current := range zones {
					if current.Connection == z.Connection && current.Control == z.Control && current.Suffix == z.Suffix {
						_, e = current.cleanup(ctx, id, target)
						break
					}
				}
			}
			if e == nil {
				z.Routes = z.Routes[1:]
				if len(z.Routes) == 0 {
					job.Zones = job.Zones[1:]
				}
				more = true
			}
		}
	}
	if e != nil {
		_, e = tx.ExecContext(ctx, "UPDATE franchise_services SET fault=$2 WHERE id=$1", id, e.Error())
	} else if more {
		_, e = tx.ExecContext(ctx, "UPDATE franchise_services SET deletion=$2::jsonb,modified=now() WHERE id=$1", id, Encode(job))
	} else {
		// All service-owned tables cascade. The token must be deleted explicitly
		// in the same transaction. Never delete the shared vault or bot agent.
		for _, name := range []string{"cardlink", "rollypay", "cryptobot"} {
			if e = s.Vault.WithTx(tx).Delete(ctx, merchantKey(id, name)); e != nil {
				return false
			}
		}
		if e = s.Vault.WithTx(tx).Delete(ctx, channelKey(id)); e != nil {
			return false
		}
		if e = s.Vault.WithTx(tx).Delete(ctx, deviceHookKey(id)); e != nil {
			return false
		}
		if e = s.Vault.WithTx(tx).Delete(ctx, botKey(id)); e == nil {
			_, e = tx.ExecContext(ctx, "DELETE FROM franchise_services WHERE id=$1 AND project_id=$2 AND deletion IS NOT NULL", id, pid)
		}
		if e == nil && tx.Commit() == nil {
			lanes.Delete(id)
			return true
		}
		return false
	}
	return e == nil && tx.Commit() == nil
}

func (s Service) purgeLoop(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			for i := 0; i < 16 && s.purgeNext(ctx); i++ {
			}
		}
	}
}
