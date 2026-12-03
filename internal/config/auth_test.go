package config

import "testing"

func TestAuthDefaults(t *testing.T) {
	c := Default()
	if c.Auth.LDAP.UserFilter != "(uid=%s)" {
		t.Fatalf("user_filter default = %q", c.Auth.LDAP.UserFilter)
	}
	if c.Auth.LDAP.TimeoutSec != 10 || c.Auth.OIDC.TimeoutSec != 10 {
		t.Fatalf("timeouts: %d %d", c.Auth.LDAP.TimeoutSec, c.Auth.OIDC.TimeoutSec)
	}
	if c.Auth.OIDC.UsernameClaim != "preferred_username" || c.Auth.OIDC.GroupsClaim != "groups" {
		t.Fatalf("oidc claim defaults: %+v", c.Auth.OIDC)
	}
	want := "http://127.0.0.1:8080/api/v1/auth/oidc/callback"
	if c.Auth.OIDC.RedirectURL != want {
		t.Fatalf("redirect = %q, want %q", c.Auth.OIDC.RedirectURL, want)
	}
	if len(c.Auth.OIDC.Scopes) != 3 || c.Auth.OIDC.Scopes[0] != "openid" {
		t.Fatalf("scopes = %v", c.Auth.OIDC.Scopes)
	}
}

func TestAuthEnvSecrets(t *testing.T) {
	t.Setenv("RACKAUTO_LDAP_BIND_PASSWORD", "ldap-secret")
	t.Setenv("RACKAUTO_OIDC_CLIENT_SECRET", "oidc-secret")
	c := Default()
	if c.Auth.LDAP.BindPassword != "ldap-secret" || c.Auth.OIDC.ClientSecret != "oidc-secret" {
		t.Fatalf("env secrets not applied: %+v", c.Auth)
	}
}

func TestAuthRedirectExplicit(t *testing.T) {
	c := Default()
	c.PublicURL = "https://rackauto.example.com/"
	c.Auth.OIDC.RedirectURL = "https://sso.example.com/callback"
	c.Auth.Normalize(c.PublicURL)
	if c.Auth.OIDC.RedirectURL != "https://sso.example.com/callback" {
		t.Fatalf("explicit redirect was overwritten: %q", c.Auth.OIDC.RedirectURL)
	}
}
