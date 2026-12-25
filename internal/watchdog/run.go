package watchdog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/looksmm/AxottleV2/internal/sitehealth"
	"github.com/looksmm/AxottleV2/internal/telegram"

	"github.com/jackc/pgx/v5/pgconn"
)

type Monitor struct {
	DB          *sql.DB
	StateFile   string
	Token, Chat string
	Announce    bool
	Managed     bool
	Key         []byte
	conn        telegram.Connection
	checkSite   func(context.Context, sitehealth.Target) error
}

// A managed connection is reloaded before each pass. A deleted or invalid
// credential must never reactivate a legacy destination.
func (m *Monitor) configure(ctx context.Context, s *State) error {
	if !m.Managed {
		return nil
	}
	c, err := telegram.Load(ctx, m.DB, m.Key)
	if err != nil {
		if errors.Is(err, telegram.ErrCredential) {
			m.conn = telegram.Connection{}
		}
		return err
	}
	if c.Revision != s.TelegramRevision {
		s.RetryAt = time.Time{}
		s.Retries = 0
		s.Backoff = nil
		// Associate existing one-recipient receipts with the imported chat
		// before an operator can replace it.
		if s.TelegramRevision == "" && len(c.Recipients) > 0 {
			bind := func(p *problem) {
				if p != nil && p.Delivered && p.Reached == nil {
					p.Reached = map[string]bool{c.Recipients[0].ID(): true}
				}
			}
			for _, node := range s.Nodes {
				for _, p := range node {
					bind(p)
				}
			}
			for _, p := range s.Paths {
				bind(p)
			}
			for _, p := range s.Probes {
				bind(p)
			}
			bind(s.Database)
		}
	}
	m.conn = c
	s.TelegramRevision = c.Revision
	return nil
}
func (m Monitor) deliver(ctx context.Context, s *State, now time.Time, changes []notice, announcement string) error {
	if !m.Managed && now.Before(s.RetryAt) {
		return nil
	}
	token, recipients := m.conn.Token, m.conn.Recipients
	if !m.Managed {
		token = m.Token
		recipients = []telegram.Recipient{{Chat: m.Chat}}
	}
	if token == "" || len(recipients) == 0 {
		return nil
	}
	var failed error
	announcementSent := false
	for i, r := range recipients {
		id := r.ID()
		delay := s.Backoff[id]
		if now.Before(delay.At) {
			continue
		}
		delete(s.Backoff, id)
		text := "Axottle · мониторинг"
		if announcement != "" {
			text += " включён\n\n" + announcement
		}
		var batch []notice
		for _, change := range changes {
			p := change.p
			// Pre-migration receipts had exactly one destination.
			if p.Reached == nil && p.Delivered {
				p.Reached = map[string]bool{recipients[0].ID(): true}
			}
			if change.recovery && !p.Reached[id] {
				continue
			}
			body := change.text
			if change.iwtsy != nil {
				body = change.iwtsy.message(p, id, body)
				if body == "" {
					continue
				}
			} else if change.rate != nil && !change.recovery && p.Reached[id] {
				v, ok := p.Rates[id]
				if !ok {
					// A receipt inherited from the node summary does not have a
					// comparable per-source percentage. Seed it without notifying.
					if p.Rates == nil {
						p.Rates = map[string]int{}
					}
					p.Rates[id] = *change.rate
					continue
				}
				d := *change.rate - v
				if change.delta <= 0 || (d > -change.delta && d < change.delta) {
					continue
				}
			} else if !change.recovery && p.Reached[id] {
				continue
			}
			line := []rune(body)
			line = line[:min(len(line), 500)]
			if len([]rune(text))+len(line) > 3400 {
				break
			}
			text += "\n\n" + string(line)
			batch = append(batch, change)
		}
		if len(batch) == 0 && announcement == "" {
			continue
		}
		if m.Managed {
			var current bool
			err := m.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM axottle_watch.telegram WHERE revision=$1)", m.conn.Revision).Scan(&current)
			if err == nil && !current {
				return nil
			}
			// Only the database-outage alert may use the last valid in-memory copy.
			if err != nil && (len(batch) != 1 || batch[0].p != s.Database) {
				return errors.New("cannot confirm Telegram revision")
			}
		}
		err := telegram.Send(ctx, token, r, text)
		if m.Managed {
			if telegram.Attempt(ctx, m.DB, m.conn.Revision, i, false, err) != nil {
				failed = errors.New("cannot record Telegram delivery")
			}
		}
		if err != nil {
			if m.Managed {
				if s.Backoff == nil {
					s.Backoff = map[string]retry{}
				}
				s.Backoff[id] = retry{At: now.Add(30 * time.Second << min(delay.Count, 5)), Count: delay.Count + 1}
			}
			failed = err
			continue
		}
		announcementSent = announcementSent || announcement != ""
		for _, change := range batch {
			p := change.p
			if change.recovery {
				delete(p.Reached, id)
				delete(p.IWTSY, id)
				delete(p.Rates, id)
			} else {
				if p.Reached == nil {
					p.Reached = map[string]bool{}
				}
				p.Reached[id] = true
				if change.rate != nil {
					if p.Rates == nil {
						p.Rates = map[string]int{}
					}
					p.Rates[id] = *change.rate
				}
				if change.iwtsy != nil {
					p.rememberIWTSY(id, change.iwtsy.percent())
				}
			}
		}
	}
	if announcementSent {
		s.Announced = true
	}
	for _, change := range changes {
		p := change.p
		complete := true
		for _, r := range recipients {
			if p.Reached[r.ID()] == change.recovery {
				complete = false
				break
			}
		}
		if complete {
			p.Delivered = !change.recovery
			if change.recovery {
				p.Confirmed = false
				p.Sample = ""
				p.Reached = nil
				p.IWTSY = nil
				if p == s.Database {
					// Clear Since as soon as the last recovery is delivered.
					// The next tick may already be a new failure.
					s.Database = nil
					s.DatabaseGood = 0
				}
			}
		}
	}
	if m.Managed {
		s.Retries = len(s.Backoff)
		return failed
	}
	if failed != nil {
		s.RetryAt = now.Add(30 * time.Second << min(s.Retries, 5))
		s.Retries++
		return failed
	}
	s.Retries = 0
	s.RetryAt = time.Time{}
	return nil
}

// databaseNotice runs on the committed scan result only. At a 30s cadence
// three successes span one minute, so a single good tick during an outage
// won't split it into multiple Telegram incidents.
func (s *State) databaseNotice(now time.Time, success bool) *notice {
	p := s.Database
	if !success {
		s.DatabaseGood = 0
		if p == nil {
			p = &problem{Incident: Incident{Since: now}}
			s.Database = p
		}
		if !p.Delivered && now.Sub(p.Since) >= 2*time.Minute {
			return &notice{p: p, text: "⚠️ Панель · нет данных мониторинга более двух минут"}
		}
		return nil
	}
	if p == nil || !p.notified() {
		s.Database, s.DatabaseGood = nil, 0
		return nil
	}
	s.DatabaseGood = min(s.DatabaseGood+1, 3)
	if s.DatabaseGood == 3 {
		return &notice{p: p, text: "✅ Панель · сбор данных восстановлен", recovery: true}
	}
	return nil
}

func (m *Monitor) Tick(ctx context.Context, dry bool) (Summary, error) {
	s, err := readState(m.StateFile)
	if err != nil {
		return Summary{}, err
	}
	// Slow HTTPS responses must not consume the timeout for agent checks.
	sites, stop := context.WithTimeout(ctx, siteBatchTimeout+2*time.Second)
	siteErr := s.measureSites(sites, m.DB, dry, m.checkSite)
	stop()
	scanCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	// This optional view is installed separately. A broken or missing
	// adapter must never roll back the health scan or suppress its alerts.
	var abuse, external []notice
	ready := m.Token != "" && m.Chat != ""
	var configErr error
	if !dry && m.Managed {
		if m.configure(scanCtx, &s) != nil {
			configErr = errors.New("cannot load Telegram settings")
		}
		ready = configErr == nil && m.conn.Token != "" && len(m.conn.Recipients) > 0
	}
	s.healthEnabled = ready && (!m.Managed || m.conn.Health)
	if !dry && ready {
		probe, done := context.WithTimeout(ctx, 2*time.Second)
		abuse, s.abuseReady = s.abuseNotices(probe, m.DB)
		external, s.probeReady = s.probeNotices(probe, m.DB)
		done()
	}
	// The site projection is an optional upgrade. Keep service and agent
	// checks running even if the projection is not readable.
	if siteErr != nil {
		siteErr = errors.New("Watch: не удалось прочитать список сайтов HTTPS")
	}
	summary, notices, err := s.scan(scanCtx, m.DB, !dry, ready)
	now := time.Now().UTC()
	var failure error
	var announcement string
	if err != nil {
		// Discard any changes made by a partially completed transaction.
		failure = errors.New("watchdog database check failed")
		var dbErr *pgconn.PgError
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(scanCtx.Err(), context.DeadlineExceeded) {
			failure = errors.New("watchdog database check failed (scan timeout)")
		} else if errors.As(err, &dbErr) {
			failure = fmt.Errorf("watchdog database check failed (SQLSTATE %s)", dbErr.Code)
		}
		if dry || ctx.Err() != nil {
			return Summary{}, failure
		}
		s, err = readState(m.StateFile)
		if err != nil {
			return Summary{}, err
		}
		notices = nil
	} else {
		if dry {
			return summary, siteErr
		}
		if m.Announce && !s.Announced && s.Telegram && s.Running && (!m.Managed || m.conn.Health) {
			announcement = summary.String()
		}
	}
	if event := s.databaseNotice(now, failure == nil); event != nil {
		notices = append(notices, *event)
	}
	if err = s.save(m.StateFile); err != nil {
		return summary, err
	}
	// Persist confirmation state and snapshots independently of Telegram.
	if !s.Running || !s.Telegram {
		return summary, errors.Join(failure, configErr, siteErr)
	}
	if m.Managed && !m.conn.Health {
		notices = nil
	}
	if failure == nil {
		notices = append(notices, abuse...)
		notices = append(notices, external...)
	}
	notifyErr := m.deliver(ctx, &s, now, notices, announcement)
	if err = s.save(m.StateFile); err != nil {
		return summary, err
	}
	return summary, errors.Join(failure, notifyErr, siteErr)
}
