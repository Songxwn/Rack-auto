// Package authn authenticates console users against external identity
// providers (AD/LDAP and OpenID Connect SSO). The local admin account and
// API token stay in the server package.
package authn

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Songxwn/Rack-auto/internal/config"
)

var (
	// ErrInvalid means the supplied credentials are wrong or ambiguous.
	ErrInvalid = errors.New("invalid credentials")
	// ErrNotAllowed means the user authenticated but is outside the allowlist.
	ErrNotAllowed = errors.New("account is not allowed")
	// ErrUnavailable means the provider could not be reached or misbehaved.
	ErrUnavailable = errors.New("identity provider unavailable")
)

// Result is a successfully authenticated external identity.
type Result struct {
	Username    string
	DisplayName string
	Email       string
	Subject     string
	Groups      []string
}

// Manager holds the enabled external providers. A nil provider is disabled.
type Manager struct {
	LDAP *LDAP
	OIDC *OIDC
}

// New builds the enabled providers. Invalid providers are disabled and
// reported, so a typo can never silently open access.
func New(cfg config.Config) (*Manager, error) {
	m := &Manager{}
	var errs []string
	if cfg.Auth.LDAP.Enabled {
		l, err := newLDAP(cfg.Auth.LDAP)
		if err != nil {
			errs = append(errs, "ldap: "+err.Error())
		} else {
			m.LDAP = l
		}
	}
	if cfg.Auth.OIDC.Enabled {
		o, err := newOIDC(cfg.Auth.OIDC)
		if err != nil {
			errs = append(errs, "oidc: "+err.Error())
		} else {
			m.OIDC = o
		}
	}
	if len(errs) > 0 {
		return m, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return m, nil
}

type allowlist struct {
	users    []string
	groups   []string
	required string
}

func newAllowlist(users, groups []string, required string) allowlist {
	return allowlist{users: users, groups: groups, required: required}
}

func (a allowlist) restricted() bool {
	return len(a.users) > 0 || len(a.groups) > 0 || a.required != ""
}

// permits checks the configured allowlists. Matching is case-insensitive and
// ignores surrounding whitespace. Empty lists allow any authenticated user.
func (a allowlist) permits(ids []string, groups []string) bool {
	if a.required != "" && !containsFold(groups, a.required) {
		return false
	}
	if len(a.groups) > 0 {
		ok := false
		for _, want := range a.groups {
			if containsFold(groups, want) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if len(a.users) > 0 {
		ok := false
		for _, want := range a.users {
			if containsFold(ids, want) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func containsFold(list []string, want string) bool {
	want = strings.TrimSpace(want)
	if want == "" {
		return false
	}
	for _, got := range list {
		if strings.EqualFold(strings.TrimSpace(got), want) {
			return true
		}
	}
	return false
}
