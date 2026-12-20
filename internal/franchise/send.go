package franchise

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/looksmm/axottle/internal/botpoll"
)

type photoSize struct {
	File          string `json:"file_id"`
	Unique        string `json:"file_unique_id"`
	Width, Height int
}

func largest(photos []photoSize) photoSize {
	var best photoSize
	for _, p := range photos {
		if p.File != "" && p.Width*p.Height >= best.Width*best.Height {
			best = p
		}
	}
	return best
}

func (p photoSize) same(q photoSize) bool {
	return p.File != "" && (p.File == q.File || p.Unique != "" && p.Unique == q.Unique)
}

// Use one clock per franchise. A sleeping bot must not block other bots,
// checkout answers, callback acknowledgements or the agent's long poll.
type sendingLane struct {
	mu       sync.Mutex
	next     time.Time
	rejected map[string]time.Time
}

var lanes sync.Map

func (l *sendingLane) wait(ctx context.Context) error {
	if delay := time.Until(l.next); delay > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	l.next = time.Now().Add(time.Second / 25)
	return nil
}

// Remember only the decoration pattern, never the chat, labels or URLs.
// A denied custom emoji should not cost an extra API call on every tap.
func decorations(rows [][]obj) string {
	var b strings.Builder
	for _, row := range rows {
		for _, key := range row {
			style, _ := key["style"].(string)
			emoji, _ := key["icon_custom_emoji_id"].(string)
			if style != "" || emoji != "" {
				b.WriteString(style)
				b.WriteByte(':')
				b.WriteString(emoji)
				b.WriteByte(',')
			}
		}
	}
	return b.String()
}

func (s Service) photo(ctx context.Context, id, source string) (photoSize, error) {
	var p photoSize
	err := s.DB.QueryRowContext(ctx, "SELECT file_id,unique_id FROM franchise_photos WHERE service=$1 AND source_hash=$2", id, source).Scan(&p.File, &p.Unique)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	return p, err
}

func (s Service) remember(ctx context.Context, id, source string, p photoSize) {
	if p.File == "" {
		return
	}
	// A cache write failure cannot turn a successfully delivered message into
	// a retry. The next upload can fill the cache again.
	_, _ = s.DB.ExecContext(ctx, `INSERT INTO franchise_photos(service,source_hash,file_id,unique_id) VALUES($1,$2,$3,$4)
 ON CONFLICT(service,source_hash) DO UPDATE SET file_id=excluded.file_id,unique_id=excluded.unique_id,updated_at=now()`, id, source, p.File, p.Unique)
}

func (r reply) request(cached photoSize) (string, obj) {
	body := obj{"chat_id": r.Chat}

	if len(r.Rows) > 0 {
		body["reply_markup"] = obj{"inline_keyboard": r.Rows}
	}
	entities := func(fields obj, name string) {
		if len(r.Entities) > 0 {
			fields[name] = r.Entities
		}
	}
	editing := r.Message > 0
	if editing {
		body["message_id"] = r.Message
	}
	photo := r.Image
	if cached.File != "" {
		photo = cached.File
	}
	if photo != "" && !(editing && cached.same(r.Current)) {
		if editing {
			media := obj{"type": "photo", "media": photo, "caption": r.Text}
			entities(media, "caption_entities")
			body["media"] = media
			return "editMessageMedia", body
		}
		entities(body, "caption_entities")
		body["photo"], body["caption"] = photo, r.Text
		return "sendPhoto", body
	}
	if editing && r.Current.File != "" {
		entities(body, "caption_entities")
		body["caption"] = r.Text
		return "editMessageCaption", body
	}
	entities(body, "entities")
	body["text"] = r.Text
	body["link_preview_options"] = obj{"is_disabled": true}
	if editing {
		return "editMessageText", body
	}
	return "sendMessage", body
}

func (s Service) send(ctx context.Context, id, token string, r reply) error {
	if r.Invoice != nil {
		return nil
	} // Never dispatch legacy queued Stars invoices.
	item, _ := lanes.LoadOrStore(id, &sendingLane{})
	lane := item.(*sendingLane)
	lane.mu.Lock()
	defer lane.mu.Unlock()
	var wait sql.NullTime
	if err := s.DB.QueryRowContext(ctx, "SELECT send_after FROM franchise_services WHERE id=$1 AND running AND deletion IS NULL", id).Scan(&wait); err != nil {
		return err
	}
	if wait.Valid && wait.Time.After(time.Now()) {
		return &botpoll.RetryAfter{Seconds: 1 + int(time.Until(wait.Time).Seconds())}
	}
	// Preserve a long body intact when it cannot be a Telegram caption.
	if (r.Image != "" || r.Current.File != "") && len(utf16.Encode([]rune(r.Text))) > 1024 {
		r.Image = ""
		if r.Current.File != "" {
			r.Message = 0
		}
	}
	var cached photoSize
	source := ""
	if r.Image != "" {
		source = hash(r.Image + "\n" + r.ImageVersion)
		var err error
		cached, err = s.photo(ctx, id, source)
		if err != nil {
			return err
		}
	}
	pattern := decorations(r.Rows)
	if len(r.Entities) > 0 {
		pattern += "text:"
		for _, entity := range r.Entities {
			pattern += entity.ID + ","
		}
	}
	if time.Now().Before(lane.rejected[pattern]) {
		r.Entities = nil
		simpleKeys(r.Rows)
	}
	// Every recovery removes one failed optional component. Never fall back
	// to a new send for an ambiguous transport failure, 429 or unchanged edit.
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		method, data := r.request(cached)
		if err := lane.wait(ctx); err != nil {
			return err
		}
		var sent struct{ Photo []photoSize }
		err := callBot(ctx, token, method, data, &sent)
		var retry *botpoll.RetryAfter
		switch {
		case err == nil:
			if method == "sendPhoto" || method == "editMessageMedia" {
				if p := largest(sent.Photo); p.File != "" && p.File != cached.File {
					s.remember(ctx, id, source, p)
				}
			}
			return nil
		case errors.As(err, &retry):
			_, _ = s.DB.ExecContext(ctx, `UPDATE franchise_services SET send_after=greatest(send_after,clock_timestamp()+$2*interval '1 second') WHERE id=$1`, id, retry.Seconds)
			return err
		case errors.Is(err, botpoll.ErrNotModified) && r.Message > 0:
			return nil
		case errors.Is(err, botpoll.ErrNotEditable) && r.Message > 0:
			r.Message = 0
		case errors.Is(err, botpoll.ErrDecorations):
			keys := simpleKeys(r.Rows)
			if !keys && len(r.Entities) == 0 {
				return err
			}
			r.Entities = nil
			if lane.rejected == nil || len(lane.rejected) >= 64 {
				lane.rejected = make(map[string]time.Time)
			}
			lane.rejected[pattern] = time.Now().Add(10 * time.Minute)
			continue
		case errors.Is(err, botpoll.ErrImage) && (method == "sendPhoto" || method == "editMessageMedia"):
			if cached.File != "" {
				if _, e := s.DB.ExecContext(ctx, "DELETE FROM franchise_photos WHERE service=$1 AND source_hash=$2 AND file_id=$3", id, source, cached.File); e != nil {
					return e
				}
				cached = photoSize{}
			} else {
				r.Image = ""
			}
		default:
			return err
		}
	}
}
