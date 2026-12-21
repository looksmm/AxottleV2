package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const cabinetCookie = "__Host-axottle-owner"
const accountPath = "/account.html"
const ownerLifetime = 30 * 24 * time.Hour
const idleLifetime = 7 * 24 * time.Hour

type owner struct {
	order
	Epoch                         int64
	Session                       string
	ownerPayment                  bool
	Username                      string
	Guest                         bool
	Access, Opened, Gift, Request string
}
type accountRequest struct {
	Contact, Currency                          string
	Percent                                    int
	Amount                                     int64
	Action, Code, Slot, Device, Current, Order string
	Access, Gift, Request                      string
	Selection                                  selection
}

func browserCookie(w http.ResponseWriter, value string) {
	age := int(ownerLifetime.Seconds())
	if value == "" {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{Name: cabinetCookie, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: age})
}
func browserToken(r *http.Request) string {
	c, e := r.Cookie(cabinetCookie)
	if e != nil || len(c.Value) != 64 || !idRE.MatchString(c.Value) {
		return ""
	}
	return c.Value
}
func cabinetHeaders(w http.ResponseWriter) {
	siteHeaders(w)
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self' data:; img-src https: data:; connect-src 'self'; frame-ancestors 'none'; form-action 'self'; base-uri 'none'")
}
func validBrowser(r *http.Request, host string) bool {
	return r.Method == "POST" && r.Header.Get("Origin") == "https://"+host && r.Header.Get("Content-Type") == "application/json"
}
func (g gate) serveCabinet(w http.ResponseWriter, r *http.Request, host, squad string) {
	cabinetHeaders(w)
	if r.Method != "GET" && !validBrowser(r, host) {
		w.WriteHeader(403)
		return
	}
	var body io.Reader
	if r.Method == "POST" {
		body = io.LimitReader(r.Body, 4097)
	}
	req, e := http.NewRequestWithContext(r.Context(), r.Method, g.store+"/franchise-store/account", body)
	if e != nil {
		w.WriteHeader(503)
		return
	}
	req.Header.Set("X-Subscription-Host", host)
	if r.Method == "GET" {
		req.Header.Set("X-Key-Proof", r.Header.Get("X-Key-Proof"))
	}
	req.Header.Set("X-Subscription-Squad", squad)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://"+host)
		if t := browserToken(r); t != "" {
			req.AddCookie(&http.Cookie{Name: cabinetCookie, Value: t})
		}
		w.Header().Set("Content-Type", "application/json")
	}
	res, e := (&http.Client{Timeout: 32 * time.Second, CheckRedirect: remoteClient.CheckRedirect}).Do(req)
	if e != nil {
		w.WriteHeader(503)
		return
	}
	defer res.Body.Close()
	for _, c := range res.Cookies() {
		if c.Name == cabinetCookie && (c.Value == "" || len(c.Value) == 64 && idRE.MatchString(c.Value)) {
			browserCookie(w, c.Value)
		}
	}
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(res.Body, 512<<10))
}
func loginCode(ctx context.Context, tx *sql.Tx, id string, chat int64, c Config) (reply, error) {
	raw := strings.ToUpper(uid()[:20])
	digest := hash(raw)
	_, e := tx.ExecContext(ctx, `INSERT INTO franchise_login(service,chat,digest,epoch,expires)
 SELECT id,$2,$3,published,now()+interval '5 minutes' FROM franchise_services WHERE id=$1 AND running
 ON CONFLICT(service,chat) DO UPDATE SET digest=$3,epoch=excluded.epoch,expires=excluded.expires`, id, chat, digest)
	if e != nil {
		return reply{}, e
	}
	msg := message(chat, fmt.Sprintf("Вход в %s\n\n%s\n\nКод действует 5 минут и только один раз. Вводите его только на %s. Если вы не запрашивали вход, никому не передавайте код.", c.Name, raw, c.Domain))
	msg.LoginDigest = digest
	return msg, nil
}
func (s Service) exchange(ctx context.Context, o owner, code string) (string, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if len(code) != 20 || !idRE.MatchString(code) {
		return "", errSession
	}
	token := uid() + uid()
	var chat int64
	e := s.DB.QueryRowContext(ctx, `WITH used AS (DELETE FROM franchise_login WHERE service=$1 AND digest=$2 AND expires>now() AND epoch=$3 RETURNING service,chat,epoch)
 INSERT INTO franchise_sessions(service,chat,epoch,digest) SELECT service,chat,epoch,$4 FROM used RETURNING chat`, o.Service, hash(code), o.Epoch, hash(token)).Scan(&chat)
	if e != nil {
		return "", errSession
	}
	return token, nil
}

const cabinetSite = ` FROM franchise_services s
 JOIN franchise_claims h ON h.service=s.id AND h.resource='host:'||$1
 JOIN franchise_claims x ON x.service=s.id AND x.resource='external:'||$2`
const cabinetScope = ` WHERE s.running AND s.deletion IS NULL AND s.live->>'Domain'=$1 AND s.live->>'External'=$2`
const sessionLifetime = ` AND touched>now()-$4*interval '1 second' AND issued>now()-$5*interval '1 second'`

func (s Service) identify(ctx context.Context, host, squad string) (owner, error) {
	var o owner
	var live []byte
	const query = `SELECT s.id,s.project_id,s.published,s.username,s.live` + cabinetSite + cabinetScope
	e := s.DB.QueryRowContext(ctx, query, host, squad).Scan(&o.Service, &o.PID, &o.Epoch, &o.Username, &live)
	if e != nil || json.Unmarshal(live, &o.Live) != nil || !o.Live.cabinet() {
		return owner{}, ErrAccess
	}
	return o, nil
}

// A cookie-only history poll needs no plans, artwork or remote configuration.
// Check the publication and the unexpired session together without touching it.
func (s Service) pollOwner(ctx context.Context, host, squad, token string) (owner, error) {
	var o owner
	if token != "" {
		o.Session = hash(token)
	}
	const query = `SELECT s.id,t.chat` + cabinetSite + `
 LEFT JOIN franchise_sessions t ON t.service=s.id AND t.epoch=s.published AND t.digest=$3` + sessionLifetime +
		cabinetScope + ` AND s.published IS NOT NULL AND s.live#>'{Cabinet,Enabled}'='true'::jsonb`
	var chat sql.NullInt64
	err := s.DB.QueryRowContext(ctx, query, host, squad, o.Session, idleLifetime.Seconds(), ownerLifetime.Seconds()).Scan(&o.Service, &chat)
	if err != nil {
		return owner{}, ErrAccess
	}
	if token == "" || !chat.Valid {
		return owner{}, errSession
	}
	o.Chat = chat.Int64
	return o, nil
}

func (s Service) session(ctx context.Context, o *owner, token, action string) error {
	if token == "" {
		return errSession
	}
	o.Session = hash(token)
	var issued time.Time
	// Background reconciliation must not keep an abandoned browser signed in.
	const active = ` WHERE digest=$1 AND service=$2 AND epoch=$3` + sessionLifetime
	args := []any{o.Session, o.Service, o.Epoch, idleLifetime.Seconds(), ownerLifetime.Seconds()}
	if action == "poll" || action == "state" || action == "partner" {
		// Still check the database on every view. Only the partner view
		// counts as activity, with at most a minute of idle-time rounding.
		var refresh bool
		const view = "SELECT chat,touched<=now()-interval '1 minute' FROM franchise_sessions" + active
		if err := s.DB.QueryRowContext(ctx, view, args...).Scan(&o.Chat, &refresh); err != nil {
			return errSession
		}
		if action != "partner" || !refresh {
			return nil
		}
	}
	const touch = "UPDATE franchise_sessions SET touched=now()" + active + " RETURNING chat,issued"
	e := s.DB.QueryRowContext(ctx, touch, args...).Scan(&o.Chat, &issued)
	if e != nil {
		return errSession
	}
	if (action == "revoke" || action == "deleteDevice") && time.Since(issued) > 5*time.Minute {
		return errors.New("Для этого действия войдите заново через Telegram.")
	}
	return nil
}
func (s Service) cabinetAPI(w http.ResponseWriter, r *http.Request, host, squad string) {
	cabinetHeaders(w)
	ctx := r.Context()
	if r.Method != "GET" && !validBrowser(r, host) {
		w.WriteHeader(403)
		return
	}
	var q accountRequest
	valid := true
	if r.Method == "POST" {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		valid = dec.Decode(&q) == nil && dec.Decode(&struct{}{}) == io.EOF
	}
	token := browserToken(r)
	ownerPoll := valid && q.Action == "poll" && q.Access == "" && q.Gift == ""
	var o owner
	var e error
	if ownerPoll {
		o, e = s.pollOwner(ctx, host, squad, token)
	} else {
		o, e = s.identify(ctx, host, squad)
	}
	if errors.Is(e, ErrAccess) {
		http.NotFound(w, r)
		return
	}
	if r.Method == "GET" {
		o.Access = r.Header.Get("X-Key-Proof")
		io.WriteString(w, cabinetPage(o))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fail := func(status int, msg string) { w.WriteHeader(status); json.NewEncoder(w).Encode(obj{"Error": msg}) }
	if !valid {
		fail(400, "Проверьте запрос.")
		return
	}
	if q.Action == "login" {
		t, err := s.exchange(ctx, o, q.Code)
		if err != nil {
			fail(401, "Код истёк или уже использован. Запросите новый в Telegram.")
			return
		}
		browserCookie(w, t)
		io.WriteString(w, "{}")
		return
	}
	if !ownerPoll {
		e = s.authorize(ctx, &o, token, q)
	}
	if errors.Is(e, errSession) {
		fail(401, "Войдите через Telegram.")
		return
	}
	if errors.Is(e, ErrUnavailable) {
		fail(503, "Данные временно недоступны. Повторите проверку.")
		return
	}
	if e != nil {
		fail(403, e.Error())
		return
	}
	result, e := s.accountAction(ctx, o, q)
	if e != nil {
		if errors.Is(e, errRemote) || errors.Is(e, ErrUnavailable) {
			fail(503, "Не удалось обновить данные. Повторите проверку.")
			return
		}
		if errors.Is(e, errOpenOrder) {
			w.WriteHeader(http.StatusConflict)
			json.NewEncoder(w).Encode(obj{"Error": e.Error(), "OpenOrder": true})
			return
		}
		if errors.Is(e, ErrConflict) {
			fail(409, "Условия изменились. Обновите кабинет и проверьте заказ.")
			return
		}
		fail(400, e.Error())
		return
	}
	if q.Action == "logout" || q.Action == "logoutAll" {
		browserCookie(w, "")
	}
	json.NewEncoder(w).Encode(result)
}
