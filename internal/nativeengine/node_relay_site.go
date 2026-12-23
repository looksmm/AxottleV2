package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
	"github.com/looksmm/AxottleV2-sdk/tcprelay"
)

type relaySiteRequest struct {
	Enabled  bool           `json:"enabled"`
	Expected time.Time      `json:"expected_updated_at"`
	Site     *tcprelay.Site `json:"site"`
}

func relayDomains(ctx context.Context, db tcprelaystore.Rows, node, bridge string) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT lower(domain) FROM nodes WHERE id=$1
 UNION SELECT lower(domain) FROM node_domains WHERE node_id=$1 ORDER BY 1`, node)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	domains := []string{}
	for rows.Next() {
		var host sql.NullString
		if err = rows.Scan(&host); err != nil {
			return nil, err
		}
		if host.Valid && host.String != "" && host.String != bridge {
			domains = append(domains, host.String)
		}
	}
	return domains, rows.Err()
}

// Keep the last confirmed binding usable during page changes. Save intent
// separately so a lost reply can only repeat or revert that exact operation.
func (j *setupJob) changeRelaySite(ctx context.Context, tx, lock *sql.Tx, c tcprelay.Config, raw, pending []byte, updated time.Time) error {
	if j.op == nil || !j.op.Can("selfsteal.manage") {
		return errors.New("Нужны права SelfSteal")
	}
	var old, want *tcprelay.Site
	if len(raw) > 0 && json.Unmarshal(raw, &old) != nil {
		return errors.New("Повреждены настройки страницы")
	}
	want = old
	if len(pending) > 0 {
		if json.Unmarshal(pending, &want) != nil {
			return errors.New("Проверьте незавершённое изменение")
		}
	}
	if q := j.relayPage; q != nil {
		if !q.Expected.Equal(updated) || len(pending) > 0 {
			return errors.New("Обновите карточку. Если операция не завершилась, нажмите «Проверить и восстановить»")
		}
		if q.Enabled != (q.Site != nil) || !q.Enabled && old == nil {
			return errors.New("Укажите шаблон, домен и обработку неизвестных соединений")
		}
		want = q.Site
	}
	c.Site = want
	if !c.Valid() {
		return errors.New("Проверьте домен страницы, шаблон и имя моста")
	}
	if want != nil {
		domains, e := relayDomains(ctx, tx, j.node, c.ServerName)
		if e != nil || !slices.Contains(domains, want.Domain) {
			return errors.New("Выберите привязанный домен ретранслятора")
		}
		j.q.Domain = want.Domain
		dns := j.api.install.dns(ctx, j.q)
		if !dns.Ready || len(dns.Addresses) != 1 || dns.Addresses[0] != c.ListenIP {
			return errors.New("Для страницы нужна одна A-запись на адрес этой ноды")
		}
	}
	intent, _ := json.Marshal(want)
	if _, e := tx.ExecContext(ctx, "UPDATE core_tcp_relays SET site_pending=$2::jsonb WHERE node_id=$1", j.node, string(intent)); e != nil {
		return e
	}
	if e := tx.Commit(); e != nil {
		return e
	}
	run, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Minute)
	defer cancel()
	perform := func(desired, previous *tcprelay.Site, inspect bool) error {
		cfg := c
		cfg.Site = desired
		data, _ := json.Marshal(cfg)
		payload := map[string]any{}
		if e := json.Unmarshal(data, &payload); e != nil {
			return e
		}
		kind := "relay.site"
		if inspect {
			kind = "relay.inspect"
		} else if previous != nil {
			payload["previous_site"] = previous
		}
		r, e := j.task(run, kind, payload, "")
		if e != nil {
			return e
		}
		if r["verified"] != true || r["backend"] != "nginx" || !inspect && r["site_enabled"] != (desired != nil) || inspect && desired != nil && r["site_ok"] != true {
			return errors.New("Агент не подтвердил конфигурацию страницы")
		}
		if e = j.api.install.verifyRelay(run, cfg); e != nil {
			return e
		}
		if desired != nil {
			return j.api.install.verifySite(run, cfg)
		}
		return nil
	}
	outcome := perform(want, old, false)
	if outcome != nil {
		var busy bool
		if e := lock.QueryRowContext(run, `SELECT EXISTS(SELECT FROM agent_tasks WHERE node_id=$1 AND kind='relay.site' AND status IN ('pending','leased','running'))`, j.node).Scan(&busy); e != nil || busy {
			return outcome
		}
		if e := perform(old, nil, true); e != nil {
			if e = perform(old, want, false); e != nil {
				return errors.Join(outcome, errors.New("Не удалось подтвердить восстановление страницы. Повторите проверку"), e)
			}
		}
		want = old
		outcome = errors.Join(outcome, errors.New("Прежняя конфигурация подтверждена"))
	}
	var value any
	if want != nil {
		b, _ := json.Marshal(want)
		value = string(b)
	}
	if _, e := lock.ExecContext(run, "UPDATE core_tcp_relays SET site=$2::jsonb,site_pending=NULL,updated_at=clock_timestamp() WHERE node_id=$1", j.node, value); e != nil {
		return e
	}
	if e := lock.Commit(); e != nil {
		return e
	}
	return outcome
}
