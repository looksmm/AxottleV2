package coreapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/looksmm/AxottleV2/internal/auth"
	"github.com/looksmm/AxottleV2/internal/secretstore"
	"golang.org/x/oauth2"
)

const telegramIssuer = "https://oauth.telegram.org"
const telegramConfigKey = "core/telegram-login"
const telegramCookie = "__Host-axo-oidc"

var telegramClientID = regexp.MustCompile(`^[0-9]{4,24}$`)
var telegramClient = &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var telegramKeys = oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), telegramClient), telegramIssuer+"/.well-known/jwks.json")

type telegramConfig struct {
	Enabled                    bool
	ClientID, Secret, Revision string
}
type telegramChallenge struct {
	Expires                                                     time.Time
	Revision, Browser, Nonce, Verifier, Admin, Session, Subject string
}

func (ws *workspace) remember(c telegramChallenge, ttl time.Duration) string {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	now := time.Now()
	for k, v := range ws.challenges {
		if !v.Expires.After(now) {
			delete(ws.challenges, k)
		}
	}
	if len(ws.challenges) >= 1024 {
		return ""
	}
	k := opaque(32)
	c.Expires = now.Add(ttl)
	ws.challenges[k] = c
	return k
}
func (ws *workspace) consume(k, browser string) (telegramChallenge, bool) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	c, ok := ws.challenges[k]
	if !ok || c.Browser != browser {
		return telegramChallenge{}, false
	}
	delete(ws.challenges, k)
	return c, c.Expires.After(time.Now())
}
func (s *Server) telegramConfig(ctx context.Context) (telegramConfig, error) {
	var cfg telegramConfig
	b, _, err := s.secrets.Get(ctx, telegramConfigKey)
	if errors.Is(err, secretstore.ErrNotFound) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err = json.Unmarshal(b, &cfg); err != nil {
		return telegramConfig{}, err
	}
	return cfg, nil
}
func (s *Server) telegramCallbackURL() string {
	if s.workspace.origin == "" {
		return ""
	}
	return s.workspace.origin + "/api/v1/workspace/telegram/callback"
}
func (s *Server) telegramStatus(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.telegramConfig(r.Context())
	enabled := err == nil && cfg.Enabled && s.workspace.origin != "" && s.setup.IsComplete()
	if r.URL.Path == "/api/v1/auth/providers" {
		respond(w, 200, map[string]any{"providers": []map[string]any{{"id": "password", "enabled": true}, {"id": "telegram", "enabled": enabled}}, "telegram_enabled": enabled})
		return
	}
	respond(w, 200, map[string]bool{"enabled": enabled})
}
func (s *Server) telegramSettings(w http.ResponseWriter, r *http.Request) {
	a := auth.AdminFromContext(r.Context())
	ctx := r.Context()
	cfg, err := s.telegramConfig(ctx)
	if err != nil {
		failure(w, 500, "Не удалось открыть настройки Telegram")
		return
	}
	if r.Method == "POST" {
		if !a.FullAccess() {
			failure(w, 403, "Нужен администратор панели")
			return
		}
		var input struct {
			confirmation
			Client  string `json:"client_id"`
			Secret  string `json:"client_secret"`
			Enabled bool   `json:"enabled"`
		}
		if !decode(w, r, &input) {
			return
		}
		if input.Client == cfg.ClientID && input.Secret == "" {
			input.Secret = cfg.Secret
		}
		if input.Enabled && (s.workspace.origin == "" || !telegramClientID.MatchString(input.Client) || len(input.Secret) < 16 || strings.ContainsAny(input.Secret, " \n\t\r")) {
			failure(w, 400, "Нужны публичный HTTPS-адрес панели, Client ID и Client Secret из BotFather")
			return
		}
		if !s.confirmWorkspace(w, r, input.confirmation) {
			return
		}
		if input.Enabled {
			cfg.ClientID = input.Client
			cfg.Secret = input.Secret
		}
		cfg.Enabled = input.Enabled
		cfg.Revision = opaque(16)
		b, _ := json.Marshal(cfg)
		if s.secrets.Put(ctx, telegramConfigKey, "oidc", b, nil) != nil {
			failure(w, 500, "Не удалось сохранить настройки")
			return
		}
		s.log(r, "telegram_login.configure", "provider", "telegram")
	}
	var linked bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM core_telegram_binding WHERE admin_id=$1 AND client_id=$2 AND verified_at>$3)", a.ID, cfg.ClientID, s.credentialBoundary.Epoch()).Scan(&linked); err != nil {
		failure(w, 500, "Не удалось прочитать привязку")
		return
	}
	respond(w, 200, map[string]any{"enabled": cfg.Enabled, "client_id": cfg.ClientID, "configured": cfg.Secret != "", "callback": s.telegramCallbackURL(), "can_manage": a.FullAccess(), "linked": linked})
}
func (s *Server) telegramUnlink(w http.ResponseWriter, r *http.Request) {
	var c confirmation
	if !decode(w, r, &c) || !s.confirmWorkspace(w, r, c) {
		return
	}
	a := auth.AdminFromContext(r.Context())
	if _, err := s.db.ExecContext(r.Context(), "DELETE FROM core_telegram_binding WHERE admin_id=$1", a.ID); err != nil {
		failure(w, 500, "Не удалось снять привязку")
		return
	}
	s.log(r, "telegram_login.unlink", "admin", a.ID)
	respond(w, 200, map[string]bool{"linked": false})
}
func (s *Server) oidcClient(cfg telegramConfig) oauth2.Config {
	return oauth2.Config{ClientID: cfg.ClientID, ClientSecret: cfg.Secret, RedirectURL: s.telegramCallbackURL(), Scopes: []string{"openid"}, Endpoint: oauth2.Endpoint{AuthURL: telegramIssuer + "/auth", TokenURL: telegramIssuer + "/token", AuthStyle: oauth2.AuthStyleInHeader}}
}
func setTelegramCookie(w http.ResponseWriter, v string, seconds int) {
	http.SetCookie(w, &http.Cookie{Name: telegramCookie, Value: v, Secure: true, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: seconds})
}
func (s *Server) telegramBegin(w http.ResponseWriter, r *http.Request) {
	if !s.sessions.SameOriginRequest(r) {
		failure(w, 403, "invalid origin")
		return
	}
	cfg, err := s.telegramConfig(r.Context())
	if err != nil || !cfg.Enabled || s.workspace.origin == "" || !s.setup.IsComplete() {
		failure(w, 409, "Вход через Telegram выключен")
		return
	}
	c := telegramChallenge{Revision: cfg.Revision, Verifier: oauth2.GenerateVerifier(), Nonce: opaque(24), Browser: opaque(32)}
	if strings.HasSuffix(r.URL.Path, "/link") {
		var conf confirmation
		if !decode(w, r, &conf) || !s.confirmWorkspace(w, r, conf) {
			return
		}
		a := auth.AdminFromContext(r.Context())
		tok, cookie := s.sessions.RequestToken(r)
		if !cookie {
			failure(w, 400, "Откройте настройки в браузере")
			return
		}
		c.Admin = a.ID
		c.Session = digestToken(tok)
	}
	state := s.workspace.remember(c, 5*time.Minute)
	if state == "" {
		failure(w, 429, "Попробуйте позже")
		return
	}
	setTelegramCookie(w, c.Browser, 300)
	client := s.oidcClient(cfg)
	respond(w, 200, map[string]string{"url": client.AuthCodeURL(state, oauth2.S256ChallengeOption(c.Verifier), oidc.Nonce(c.Nonce))})
}
func verifyTelegram(ctx context.Context, ks oidc.KeySet, raw, client, nonce string) (string, error) {
	v := oidc.NewVerifier(telegramIssuer, ks, &oidc.Config{ClientID: client, SupportedSigningAlgs: []string{"RS256", "ES256", "EdDSA"}})
	token, err := v.Verify(ctx, raw)
	if err != nil || nonce == "" || token.Nonce != nonce || token.Subject == "" || len(token.Subject) > 255 || token.IssuedAt.Before(time.Now().Add(-6*time.Minute)) || token.IssuedAt.After(time.Now().Add(time.Minute)) {
		return "", errors.New("invalid Telegram identity")
	}
	return token.Subject, nil
}
func (s *Server) telegramCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	fail := func() { http.Redirect(w, r, "/login?telegram=error", 303) }
	b, err := r.Cookie(telegramCookie)
	if err != nil {
		fail()
		return
	}
	c, ok := s.workspace.consume(r.URL.Query().Get("state"), b.Value)
	code := r.URL.Query().Get("code")
	if !ok || code == "" || len(code) > 4096 || c.Verifier == "" {
		fail()
		return
	}
	setTelegramCookie(w, "", -1)
	ctx := oidc.ClientContext(r.Context(), telegramClient)
	cfg, err := s.telegramConfig(ctx)
	if err != nil || !cfg.Enabled || c.Revision != cfg.Revision {
		fail()
		return
	}
	client := s.oidcClient(cfg)
	t, err := client.Exchange(ctx, code, oauth2.VerifierOption(c.Verifier))
	if err != nil {
		fail()
		return
	}
	raw, _ := t.Extra("id_token").(string)
	sub, err := verifyTelegram(ctx, telegramKeys, raw, cfg.ClientID, c.Nonce)
	if err != nil {
		fail()
		return
	}
	if c.Admin != "" {
		tok, cookie := s.sessions.RequestToken(r)
		if !cookie || digestToken(tok) != c.Session {
			fail()
			return
		}
		a, err := s.auth.ValidateToken(ctx, tok)
		if err != nil || a.ID != c.Admin {
			fail()
			return
		}
		_, err = s.db.ExecContext(ctx, `INSERT INTO core_telegram_binding(admin_id,client_id,subject) VALUES($1,$2,$3)
 ON CONFLICT(admin_id) DO UPDATE SET client_id=excluded.client_id,subject=excluded.subject,verified_at=now()`, a.ID, cfg.ClientID, sub)
		if err != nil {
			http.Redirect(w, r, "/new/settings?telegram=error", 303)
			return
		}
		s.log(r.WithContext(auth.ContextWithAdmin(ctx, a)), "telegram_login.link", "admin", a.ID)
		http.Redirect(w, r, "/new/settings?telegram=linked", 303)
		return
	}
	ticket := s.workspace.remember(telegramChallenge{Subject: sub, Revision: c.Revision}, 2*time.Minute)
	if ticket == "" {
		fail()
		return
	}
	setTelegramCookie(w, ticket, 120)
	http.Redirect(w, r, "/login?telegram=finish", 303)
}
func (s *Server) telegramFinish(w http.ResponseWriter, r *http.Request) {
	if !s.sessions.SameOriginRequest(r) {
		failure(w, 403, "invalid origin")
		return
	}
	var input struct {
		TOTP string `json:"totp_code"`
	}
	if !decode(w, r, &input) {
		return
	}
	bad := func() {
		failure(w, 401, "Не удалось войти. Проверьте привязку Telegram и повторите вход.")
	}
	b, err := r.Cookie(telegramCookie)
	if err != nil {
		bad()
		return
	}
	c, ok := s.workspace.consume(b.Value, "")
	setTelegramCookie(w, "", -1)
	if !ok || c.Subject == "" {
		bad()
		return
	}
	ctx := r.Context()
	cfg, err := s.telegramConfig(ctx)
	if err != nil || !cfg.Enabled || c.Revision != cfg.Revision {
		bad()
		return
	}
	var id string
	if s.db.QueryRowContext(ctx, "SELECT admin_id FROM core_telegram_binding WHERE client_id=$1 AND subject=$2 AND verified_at>$3", cfg.ClientID, c.Subject, s.credentialBoundary.Epoch()).Scan(&id) != nil {
		bad()
		return
	}
	guard := "telegram:" + id
	release := s.sessions.LoginGuard.Begin(guard)
	if release == nil {
		failure(w, 429, "Повторите вход позднее")
		return
	}
	defer release()
	if err := s.auth.CheckSecondFactor(ctx, id, input.TOTP); err != nil {
		if errors.Is(err, auth.ErrTOTPRequired) {
			ticket := s.workspace.remember(c, time.Until(c.Expires))
			if ticket != "" {
				setTelegramCookie(w, ticket, 120)
				respond(w, 200, map[string]bool{"totp_required": true})
				return
			}
		} else {
			s.sessions.LoginGuard.Fail(guard)
		}
		bad()
		return
	}
	session, err := s.auth.IssueSession(ctx, id)
	if err != nil {
		bad()
		return
	}
	s.sessions.LoginGuard.Reset(guard)
	s.sessions.SetSessionCookie(w, r, session)
	respond(w, 200, map[string]bool{"ok": true})
}
