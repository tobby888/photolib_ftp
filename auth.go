package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	loginCookie   = "photolib-ftp-login"
	sessionCookie = "photolib-ftp-session"
	sessionTTL    = 8 * time.Hour
)

var validToken = regexp.MustCompile(`^[a-zA-Z0-9_-]{43}$`)
var validSubject = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)

type user struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Admin       bool   `json:"admin"`
}

type session struct {
	mu                sync.Mutex
	user              user
	expires, verified time.Time
}

func randomToken() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func (s *service) cookieName(name string) string {
	if strings.HasPrefix(s.cfg.publicURL, "https://") {
		return "__Host-" + name
	}
	return name
}

func (s *service) cookie(w http.ResponseWriter, name, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(name), Value: value, MaxAge: age, Path: "/",
		HttpOnly: true, Secure: strings.HasPrefix(s.cfg.publicURL, "https://"), SameSite: http.SameSiteLaxMode})
}

func (s *service) login(w http.ResponseWriter, r *http.Request) {
	state, verifier := randomToken(), randomToken()
	hash := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(hash[:])
	params := url.Values{
		"client_id": {s.cfg.clientID}, "redirect_uri": {s.cfg.publicURL + "/auth/callback"}, "response_type": {"code"},
		"state": {state}, "challenge": {challenge}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
	}
	s.cookie(w, loginCookie, state+"."+verifier, 600)
	http.Redirect(w, r, s.cfg.idpURL+"/oauth/authorize?"+params.Encode(), http.StatusSeeOther)
}

func (s *service) callback(w http.ResponseWriter, r *http.Request) {
	u, ok := s.exchange(r)
	s.cookie(w, loginCookie, "", -1)
	if err := s.logAudit(u.ID, webIP(r), "单点登录", u.Username, ok); err != nil || !ok {
		http.Redirect(w, r, "/#login?error=failed", http.StatusSeeOther)
		return
	}
	s.clearSession(r)
	sid := randomToken()
	now := time.Now()
	s.sessions.Range(func(k, v any) bool {
		if !now.Before(v.(*session).expires) {
			s.sessions.Delete(k)
		}
		return true
	})
	s.sessions.Store(sid, &session{user: u, verified: now, expires: now.Add(sessionTTL)})
	s.cookie(w, sessionCookie, sid, int(sessionTTL.Seconds()))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *service) exchange(r *http.Request) (user, bool) {
	cookie, err := r.Cookie(s.cookieName(loginCookie))
	code, state := r.URL.Query().Get("code"), r.URL.Query().Get("state")
	if err != nil || !validToken.MatchString(code) || !validToken.MatchString(state) {
		return user{}, false
	}
	expected, verifier, found := strings.Cut(cookie.Value, ".")
	if !found || subtle.ConstantTimeCompare([]byte(expected), []byte(state)) != 1 || !validToken.MatchString(verifier) {
		return user{}, false
	}
	payload := map[string]string{"clientId": s.cfg.clientID, "clientSecret": s.cfg.clientSecret, "code": code, "verifier": verifier, "redirectUri": s.cfg.publicURL + "/auth/callback"}
	var result struct {
		user
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
	}
	if err := s.idp(r.Context(), "/token", payload, &result); err != nil || !validSubject.MatchString(result.ID) || result.AccessToken == "" {
		return user{}, false
	}
	// The console needs only the subject. Re-check membership via the app API instead of
	// persisting OAuth credentials or extending the life of camera passwords with a token.
	go func() {
		for _, token := range []string{result.RefreshToken, result.AccessToken} {
			if token != "" {
				_ = s.idp(context.Background(), "/token/revoke", map[string]string{"token": token}, nil)
			}
		}
	}()
	return result.user, true
}

func (s *service) membership(ctx context.Context, id string) (user, bool) {
	var claims struct {
		user
		Enabled            bool `json:"enabled"`
		MustChangePassword bool `json:"mustChangePassword"`
	}
	err := s.idp(ctx, "/users/"+url.PathEscape(id), nil, &claims)
	return claims.user, err == nil && claims.ID == id && claims.Enabled && !claims.MustChangePassword
}

func (s *service) current(r *http.Request) (user, bool) {
	cookie, err := r.Cookie(s.cookieName(sessionCookie))
	if err != nil {
		return user{}, false
	}
	entry, ok := s.sessions.Load(cookie.Value)
	if !ok {
		return user{}, false
	}
	sess := entry.(*session)
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if time.Now().Before(sess.expires) {
		if time.Since(sess.verified) < 2*time.Minute {
			return sess.user, true
		}
		if u, ok := s.membership(r.Context(), sess.user.ID); ok {
			sess.user, sess.verified = u, time.Now()
			return u, true
		}
	}
	s.sessions.Delete(cookie.Value)
	return user{}, false
}

func (s *service) clearSession(r *http.Request) {
	if c, err := r.Cookie(s.cookieName(sessionCookie)); err == nil {
		s.sessions.Delete(c.Value)
	}
}

func (s *service) logout(w http.ResponseWriter, r *http.Request) {
	if u, ok := s.current(r); ok {
		s.logAudit(u.ID, webIP(r), "退出登录", u.Username, true)
	}
	s.clearSession(r)
	s.cookie(w, sessionCookie, "", -1)
	writeOK(w, nil)
}
