package authn

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/Songxwn/Rack-auto/internal/config"
)

// OIDC implements OpenID Connect authorization-code login with PKCE.
type OIDC struct {
	cfg      config.OIDCAuth
	oauth    *oauth2.Config
	provider *oidc.Provider
	http     *http.Client
}

func newOIDC(c config.OIDCAuth) (*OIDC, error) {
	if c.Issuer == "" {
		return nil, fmt.Errorf("issuer is required")
	}
	if c.ClientID == "" {
		return nil, fmt.Errorf("client_id is required")
	}
	if c.RedirectURL == "" {
		return nil, fmt.Errorf("redirect_url is required (set public_url or redirect_url)")
	}
	timeout := time.Duration(c.TimeoutSec) * time.Second
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{
		InsecureSkipVerify: c.InsecureSkipVerify,
		MinVersion:         tls.VersionTLS12,
	}
	client := &http.Client{Timeout: timeout, Transport: tr}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	ctx = oidc.ClientContext(ctx, client)
	provider, err := oidc.NewProvider(ctx, c.Issuer)
	if err != nil {
		return nil, fmt.Errorf("discover issuer: %w", err)
	}
	return &OIDC{
		cfg: c,
		oauth: &oauth2.Config{
			ClientID:     c.ClientID,
			ClientSecret: c.ClientSecret,
			Endpoint:     provider.Endpoint(),
			RedirectURL:  c.RedirectURL,
			Scopes:       c.Scopes,
		},
		provider: provider,
		http:     client,
	}, nil
}

// AuthCodeURL builds the provider redirect. PKCE is always enabled.
func (o *OIDC) AuthCodeURL(state, nonce, verifier string) string {
	return o.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier))
}

// Exchange redeems the authorization code and validates the ID token.
func (o *OIDC) Exchange(ctx context.Context, code, nonce, verifier string) (Result, error) {
	ctx = context.WithValue(ctx, oauth2.HTTPClient, o.http)
	tok, err := o.oauth.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return Result{}, fmt.Errorf("%w: exchange code: %v", ErrUnavailable, err)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return Result{}, fmt.Errorf("%w: provider returned no id_token", ErrUnavailable)
	}
	idToken, err := o.provider.VerifierContext(ctx, &oidc.Config{ClientID: o.cfg.ClientID}).Verify(ctx, raw)
	if err != nil {
		return Result{}, fmt.Errorf("%w: verify id_token: %v", ErrUnavailable, err)
	}
	var claims map[string]any
	if err := idToken.Claims(&claims); err != nil {
		return Result{}, fmt.Errorf("%w: parse claims: %v", ErrUnavailable, err)
	}
	if got := stringClaim(claims, "nonce"); got != nonce {
		return Result{}, fmt.Errorf("%w: nonce mismatch", ErrUnavailable)
	}

	username := stringClaim(claims, o.cfg.UsernameClaim)
	email := stringClaim(claims, o.cfg.EmailClaim)
	if username == "" {
		username = email
	}
	if username == "" {
		username = idToken.Subject
	}
	display := stringClaim(claims, o.cfg.DisplayNameClaim)
	groups := groupClaim(claims, o.cfg.GroupsClaim)

	allowed := newAllowlist(o.cfg.AllowedUsers, o.cfg.AllowedGroups, o.cfg.RequiredGroup)
	if allowed.restricted() && !allowed.permits([]string{username, email, idToken.Subject}, groups) {
		return Result{}, ErrNotAllowed
	}
	return Result{
		Username:    username,
		DisplayName: display,
		Email:       email,
		Subject:     idToken.Subject,
		Groups:      groups,
	}, nil
}

func stringClaim(m map[string]any, key string) string {
	if key == "" {
		return ""
	}
	switch v := m[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		if len(v) > 0 {
			if s, ok := v[0].(string); ok {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func groupClaim(m map[string]any, key string) []string {
	if key == "" {
		return nil
	}
	switch v := m[key].(type) {
	case []any:
		var out []string
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	case []string:
		return v
	case string:
		return strings.FieldsFunc(v, func(r rune) bool {
			return r == ',' || r == ';' || r == ' '
		})
	}
	return nil
}
