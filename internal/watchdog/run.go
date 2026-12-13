package watchdog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

type Monitor struct {
	DB          *sql.DB
	StateFile   string
	Token, Chat string
	Announce    bool
}

func (m Monitor) send(ctx context.Context, text string) error {
	if !regexp.MustCompile(`^[0-9]+:[\w-]+$`).MatchString(m.Token) || !regexp.MustCompile(`^[1-9][0-9]*$`).MatchString(m.Chat) {
		return errors.New("invalid Telegram credentials")
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	data := url.Values{"chat_id": {m.Chat}, "text": {text}, "disable_web_page_preview": {"true"}}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://api.telegram.org/bot"+m.Token+"/sendMessage", strings.NewReader(data.Encode()))
	if err != nil {
		return errors.New("Telegram request unavailable")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	// url.Error includes the token in the URL.
	if err != nil {
		return errors.New("Telegram transport unavailable")
	}
	defer resp.Body.Close()
	var reply struct{ OK bool }
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&reply) != nil || !reply.OK {
		return fmt.Errorf("Telegram rejected message (HTTP %d)", resp.StatusCode)
	}
	return nil
}

func (m Monitor) deliver(ctx context.Context, s *State, now time.Time, changes []notice, announcement string) error {
	if now.Before(s.RetryAt) {
		return nil
	}
	text := "Axottle · мониторинг"
	if announcement != "" {
		text += " включён\n\n" + announcement
	}
	var batch []notice
	for _, change := range changes {
		line := []rune(change.text)
		line = line[:min(len(line), 500)]
		if len([]rune(text))+len(line) > 3400 {
			break
		}
		text += "\n\n" + string(line)
		batch = append(batch, change)
	}
	if len(batch) == 0 && announcement == "" {
		return nil
	}
	if err := m.send(ctx, text); err != nil {
		s.RetryAt = now.Add(30 * time.Second << min(s.Retries, 5))
		s.Retries++
		return err
	}
	if announcement != "" {
		s.Announced = true
	}
	for _, change := range batch {
		change.p.Delivered = !change.recovery
		if change.recovery {
			change.p.Confirmed = false
			change.p.Sample = ""
		}
	}
	s.Retries = 0
	s.RetryAt = time.Time{}
	return nil
}

func (m Monitor) Tick(ctx context.Context, dry bool) (Summary, error) {
	s, err := readState(m.StateFile)
	if err != nil {
		return Summary{}, err
	}
	scanCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	// This optional view is installed separately. A broken or missing
	// adapter must never roll back the health scan or suppress its alerts.
	var abuse, external []notice
	if !dry && m.Token != "" && m.Chat != "" {
		probe, done := context.WithTimeout(ctx, 2*time.Second)
		abuse, s.abuseReady = s.abuseNotices(probe, m.DB)
		external, s.probeReady = s.probeNotices(probe, m.DB)
		done()
	}
	summary, notices, err := s.scan(scanCtx, m.DB, !dry, m.Token != "" && m.Chat != "")
	now := time.Now().UTC()
	var failure error
	var announcement string
	if err != nil {
		// Discard any changes made by a partially completed transaction.
		failure = errors.New("watchdog database check failed")
		var dbErr *pgconn.PgError
		if errors.As(err, &dbErr) {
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
		if s.Database == nil {
			s.Database = &problem{Incident: Incident{Since: now}}
		}
		if !s.Database.Delivered && now.Sub(s.Database.Since) >= 2*time.Minute {
			notices = append(notices, notice{s.Database, "⚠️ Панель · нет данных мониторинга более двух минут", false})
		}
	} else {
		if dry {
			return summary, nil
		}
		if s.Database != nil && s.Database.Delivered {
			notices = append(notices, notice{s.Database, "✅ Панель · сбор данных восстановлен", true})
		} else {
			s.Database = nil
		}
		if m.Announce && !s.Announced && s.Telegram && s.Running {
			announcement = summary.String()
		}
	}
	if err = s.save(m.StateFile); err != nil {
		return summary, err
	}
	// Persist confirmation state and snapshots independently of Telegram.
	if !s.Running || !s.Telegram {
		return summary, failure
	}
	if err == nil {
		notices = append(notices, abuse...)
		notices = append(notices, external...)
	}
	notifyErr := m.deliver(ctx, &s, now, notices, announcement)
	if err = s.save(m.StateFile); err != nil {
		return summary, err
	}
	return summary, errors.Join(failure, notifyErr)
}
