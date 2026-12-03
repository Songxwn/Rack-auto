package config

import (
	"os"
	"strings"
)

// Auth configures optional external authentication. The built-in local
// account keeps working as a break-glass login.
type Auth struct {
	LDAP LDAPAuth `yaml:"ldap" json:"ldap"`
	OIDC OIDCAuth `yaml:"oidc" json:"oidc"`
}

// LDAPAuth authenticates console users against AD / OpenLDAP.
type LDAPAuth struct {
	Enabled            bool     `yaml:"enabled" json:"enabled"`
	URL                string   `yaml:"url" json:"url"` // ldap:// or ldaps://
	StartTLS           bool     `yaml:"start_tls" json:"start_tls"`
	InsecureSkipVerify bool     `yaml:"insecure_skip_verify" json:"insecure_skip_verify"`
	BindDN             string   `yaml:"bind_dn" json:"bind_dn"`
	BindPassword       string   `yaml:"bind_password" json:"bind_password"`
	ClearBindPassword  bool     `yaml:"-" json:"bind_password_clear,omitempty"`
	BaseDN             string   `yaml:"base_dn" json:"base_dn"`
	UserFilter         string   `yaml:"user_filter" json:"user_filter"` // exactly one %s
	UserDN             string   `yaml:"user_dn" json:"user_dn"`         // alternative to search; one %s
	RequiredGroup      string   `yaml:"required_group" json:"required_group"`
	AllowedGroups      []string `yaml:"allowed_groups" json:"allowed_groups"`
	AllowedUsers       []string `yaml:"allowed_users" json:"allowed_users"`
	UsernameAttr       string   `yaml:"username_attr" json:"username_attr"`
	DisplayNameAttr    string   `yaml:"display_name_attr" json:"display_name_attr"`
	EmailAttr          string   `yaml:"email_attr" json:"email_attr"`
	TimeoutSec         int      `yaml:"timeout_sec" json:"timeout_sec"`
}

// OIDCAuth enables OpenID Connect single sign-on (Entra ID, Keycloak, Okta,
// Auth0, Google, …). PKCE is always used.
type OIDCAuth struct {
	Enabled            bool     `yaml:"enabled" json:"enabled"`
	Issuer             string   `yaml:"issuer" json:"issuer"`
	ClientID           string   `yaml:"client_id" json:"client_id"`
	ClientSecret       string   `yaml:"client_secret" json:"client_secret"`
	ClearClientSecret  bool     `yaml:"-" json:"client_secret_clear,omitempty"`
	RedirectURL        string   `yaml:"redirect_url" json:"redirect_url"`
	Scopes             []string `yaml:"scopes" json:"scopes"`
	UsernameClaim      string   `yaml:"username_claim" json:"username_claim"`
	DisplayNameClaim   string   `yaml:"display_name_claim" json:"display_name_claim"`
	EmailClaim         string   `yaml:"email_claim" json:"email_claim"`
	GroupsClaim        string   `yaml:"groups_claim" json:"groups_claim"`
	RequiredGroup      string   `yaml:"required_group" json:"required_group"`
	AllowedGroups      []string `yaml:"allowed_groups" json:"allowed_groups"`
	AllowedUsers       []string `yaml:"allowed_users" json:"allowed_users"`
	InsecureSkipVerify bool     `yaml:"insecure_skip_verify" json:"insecure_skip_verify"`
	TimeoutSec         int      `yaml:"timeout_sec" json:"timeout_sec"`
}

// Normalize fills defaults and applies secret environment overrides.
func (a *Auth) Normalize(publicURL string) {
	if v := strings.TrimSpace(os.Getenv("RACKAUTO_LDAP_BIND_PASSWORD")); v != "" {
		a.LDAP.BindPassword = v
	}
	if v := strings.TrimSpace(os.Getenv("RACKAUTO_OIDC_CLIENT_SECRET")); v != "" {
		a.OIDC.ClientSecret = v
	}

	l := &a.LDAP
	l.URL = strings.TrimSpace(l.URL)
	l.BindDN = strings.TrimSpace(l.BindDN)
	l.BaseDN = strings.TrimSpace(l.BaseDN)
	l.UserDN = strings.TrimSpace(l.UserDN)
	l.UserFilter = strings.TrimSpace(l.UserFilter)
	l.RequiredGroup = strings.TrimSpace(l.RequiredGroup)
	l.AllowedGroups = cleanList(l.AllowedGroups)
	l.AllowedUsers = cleanList(l.AllowedUsers)
	if l.UserFilter == "" {
		l.UserFilter = "(uid=%s)"
	}
	if l.UsernameAttr == "" {
		l.UsernameAttr = "uid"
	}
	if l.DisplayNameAttr == "" {
		l.DisplayNameAttr = "displayName"
	}
	if l.EmailAttr == "" {
		l.EmailAttr = "mail"
	}
	if l.TimeoutSec <= 0 {
		l.TimeoutSec = 10
	}

	o := &a.OIDC
	o.Issuer = strings.TrimRight(strings.TrimSpace(o.Issuer), "/")
	o.ClientID = strings.TrimSpace(o.ClientID)
	o.RedirectURL = strings.TrimSpace(o.RedirectURL)
	if o.RedirectURL == "" && publicURL != "" {
		o.RedirectURL = strings.TrimRight(publicURL, "/") + "/api/v1/auth/oidc/callback"
	}
	if len(o.Scopes) == 0 {
		o.Scopes = []string{"openid", "profile", "email"}
	}
	if o.UsernameClaim == "" {
		o.UsernameClaim = "preferred_username"
	}
	if o.DisplayNameClaim == "" {
		o.DisplayNameClaim = "name"
	}
	if o.EmailClaim == "" {
		o.EmailClaim = "email"
	}
	if o.GroupsClaim == "" {
		o.GroupsClaim = "groups"
	}
	o.RequiredGroup = strings.TrimSpace(o.RequiredGroup)
	o.AllowedGroups = cleanList(o.AllowedGroups)
	o.AllowedUsers = cleanList(o.AllowedUsers)
	if o.TimeoutSec <= 0 {
		o.TimeoutSec = 10
	}
}

func cleanList(in []string) []string {
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
