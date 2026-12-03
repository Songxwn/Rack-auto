package config

import (
	"os"
	"strings"
)

// Auth configures optional external authentication. The built-in local
// account keeps working as a break-glass login, unless it is disabled by an
// operator upstream (there is no such switch yet).
type Auth struct {
	LDAP LDAPAuth `yaml:"ldap"`
	OIDC OIDCAuth `yaml:"oidc"`
}

// LDAPAuth authenticates console users against AD / OpenLDAP.
type LDAPAuth struct {
	Enabled            bool     `yaml:"enabled"`
	URL                string   `yaml:"url"` // ldap:// or ldaps://
	StartTLS           bool     `yaml:"start_tls"`
	InsecureSkipVerify bool     `yaml:"insecure_skip_verify"`
	BindDN             string   `yaml:"bind_dn"`
	BindPassword       string   `yaml:"bind_password"`
	BaseDN             string   `yaml:"base_dn"`
	UserFilter         string   `yaml:"user_filter"` // exactly one %s
	UserDN             string   `yaml:"user_dn"`     // alternative to search; one %s
	RequiredGroup      string   `yaml:"required_group"`
	AllowedGroups      []string `yaml:"allowed_groups"`
	AllowedUsers       []string `yaml:"allowed_users"`
	UsernameAttr       string   `yaml:"username_attr"`
	DisplayNameAttr    string   `yaml:"display_name_attr"`
	EmailAttr          string   `yaml:"email_attr"`
	TimeoutSec         int      `yaml:"timeout_sec"`
}

// OIDCAuth enables OpenID Connect single sign-on (Entra ID, Keycloak, Okta,
// Auth0, Google, …). PKCE is always used.
type OIDCAuth struct {
	Enabled            bool     `yaml:"enabled"`
	Issuer             string   `yaml:"issuer"`
	ClientID           string   `yaml:"client_id"`
	ClientSecret       string   `yaml:"client_secret"`
	RedirectURL        string   `yaml:"redirect_url"`
	Scopes             []string `yaml:"scopes"`
	UsernameClaim      string   `yaml:"username_claim"`
	DisplayNameClaim   string   `yaml:"display_name_claim"`
	EmailClaim         string   `yaml:"email_claim"`
	GroupsClaim        string   `yaml:"groups_claim"`
	RequiredGroup      string   `yaml:"required_group"`
	AllowedGroups      []string `yaml:"allowed_groups"`
	AllowedUsers       []string `yaml:"allowed_users"`
	InsecureSkipVerify bool     `yaml:"insecure_skip_verify"`
	TimeoutSec         int      `yaml:"timeout_sec"`
}

func (a *Auth) normalize(publicURL string) {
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
