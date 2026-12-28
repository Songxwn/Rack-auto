package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"github.com/Songxwn/Rack-auto/internal/logging"
)

const oidcStateCookie = "rackauto_oidc_state"

func (s *Server) authConfig(w http.ResponseWriter, _ *http.Request) {
	mgr := s.authManager()
	ldap := mgr != nil && mgr.LDAP != nil
	oidc := mgr != nil && mgr.OIDC != nil
	writeJSON(w, 200, map[string]any{
		"local":          true,
		"ldap":           ldap,
		"oidc":           oidc,
		"oidc_login_url": "/api/v1/auth/oidc/login",
	})
}

func randomToken(bytes int) (string, error) {
	b := make([]byte, bytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *Server) oidcLogin(w http.ResponseWriter, r *http.Request) {
	mgr := s.authManager()
	if mgr == nil || mgr.OIDC == nil {
		http.NotFound(w, r)
		return
	}
	state, err := randomToken(24)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	nonce, err := randomToken(24)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	verifier, err := randomToken(32)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	c := &http.Cookie{
		Name:     oidcStateCookie,
		Value:    state + "." + nonce + "." + verifier,
		Path:     "/",
		MaxAge:   600,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		c.Secure = true
	}
	http.SetCookie(w, c)
	http.Redirect(w, r, mgr.OIDC.AuthCodeURL(state, nonce, verifier), http.StatusFound)
}

func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	mgr := s.authManager()
	if mgr == nil || mgr.OIDC == nil {
		http.NotFound(w, r)
		return
	}
	fail := func(msg string, err error) {
		if err != nil {
			logging.Warnf("oidc login: %s: %v", msg, err)
		} else {
			logging.Warnf("oidc login: %s", msg)
		}
		s.clearOIDCCookie(w, r)
		http.Redirect(w, r, "/?sso_error=1", http.StatusFound)
	}

	c, err := r.Cookie(oidcStateCookie)
	if err != nil || c.Value == "" {
		fail("missing state cookie", nil)
		return
	}
	parts := strings.SplitN(c.Value, ".", 3)
	if len(parts) != 3 {
		fail("malformed state cookie", nil)
		return
	}
	state, nonce, verifier := parts[0], parts[1], parts[2]
	if got := r.URL.Query().Get("state"); subtle.ConstantTimeCompare([]byte(got), []byte(state)) != 1 {
		fail("state mismatch", nil)
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		fail("provider error: "+e+" "+r.URL.Query().Get("error_description"), nil)
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		fail("missing code", nil)
		return
	}
	res, err := mgr.OIDC.Exchange(r.Context(), code, nonce, verifier)
	if err != nil {
		fail("exchange", err)
		return
	}
	s.clearOIDCCookie(w, r)
	id := s.newSessionAuth(res.Username, authOIDC, res.Subject)
	s.setSessionCookie(w, r, id, int(sessionTTL.Seconds()))
	s.Store.AddEvent("info", "控制台登录 "+res.Username+" (oidc)", "")
	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) clearOIDCCookie(w http.ResponseWriter, r *http.Request) {
	c := &http.Cookie{
		Name:     oidcStateCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		c.Secure = true
	}
	http.SetCookie(w, c)
}
