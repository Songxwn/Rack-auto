package server

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"

	"github.com/Songxwn/Rack-auto/internal/authn"
	"github.com/Songxwn/Rack-auto/internal/config"
)

const authSettingsKey = "auth_config"

func (s *Server) publicURL() string {
	if s.Store != nil {
		if v := strings.TrimSpace(s.Store.Setting("public_url", "")); v != "" {
			return strings.TrimRight(v, "/")
		}
	}
	return strings.TrimRight(s.Cfg.PublicURL, "/")
}

// effectiveAuth loads the DB override first, then the YAML config. The source
// string is shown in the console so operators know where the values live.
func (s *Server) effectiveAuth() (config.Auth, string) {
	if s.Store != nil {
		if raw := strings.TrimSpace(s.Store.Setting(authSettingsKey, "")); raw != "" {
			var a config.Auth
			if err := json.Unmarshal([]byte(raw), &a); err == nil {
				a.Normalize(s.publicURL())
				return a, "db"
			}
		}
	}
	a := s.Cfg.Auth
	a.Normalize(s.publicURL())
	if a.LDAP.Enabled || a.OIDC.Enabled {
		return a, "yaml"
	}
	return a, "default"
}

func (s *Server) getAuthSettings(w http.ResponseWriter, _ *http.Request) {
	a, source := s.effectiveAuth()
	mgr := s.authManager()
	v := authView(a)
	writeJSON(w, 200, map[string]any{
		"source": source,
		"ldap":   v.LDAP,
		"oidc":   v.OIDC,
		"active": map[string]bool{
			"ldap": mgr != nil && mgr.LDAP != nil,
			"oidc": mgr != nil && mgr.OIDC != nil,
		},
	})
}

func (s *Server) putAuthSettings(w http.ResponseWriter, r *http.Request) {
	var in config.Auth
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	cur, _ := s.effectiveAuth()
	if in.LDAP.BindPassword == "" && !in.LDAP.ClearBindPassword {
		in.LDAP.BindPassword = cur.LDAP.BindPassword
	}
	if in.OIDC.ClientSecret == "" && !in.OIDC.ClearClientSecret {
		in.OIDC.ClientSecret = cur.OIDC.ClientSecret
	}
	in.LDAP.ClearBindPassword = false
	in.OIDC.ClearClientSecret = false
	in.Normalize(s.publicURL())

	mgr, err := authn.New(in)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	// Environment secrets win at runtime; do not copy them into SQLite.
	envLDAP := strings.TrimSpace(os.Getenv("RACKAUTO_LDAP_BIND_PASSWORD")) != ""
	envOIDC := strings.TrimSpace(os.Getenv("RACKAUTO_OIDC_CLIENT_SECRET")) != ""
	persist := in
	if envLDAP {
		persist.LDAP.BindPassword = ""
	}
	if envOIDC {
		persist.OIDC.ClientSecret = ""
	}
	b, err := json.Marshal(persist)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if err := s.Store.SetSetting(authSettingsKey, string(b)); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	s.setAuthManager(mgr)
	s.Store.AddEvent("info", authEvent(in), "")
	s.getAuthSettings(w, r)
}

func (s *Server) resetAuthSettings(w http.ResponseWriter, r *http.Request) {
	a := s.Cfg.Auth
	a.Normalize(s.publicURL())
	mgr, err := authn.New(a)
	if err != nil {
		http.Error(w, "YAML auth config is invalid: "+err.Error(), 400)
		return
	}
	if err := s.Store.SetSetting(authSettingsKey, ""); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	s.setAuthManager(mgr)
	s.Store.AddEvent("info", "外部认证已恢复为配置文件设置", "")
	s.getAuthSettings(w, r)
}

type authViews struct {
	LDAP map[string]any `json:"ldap"`
	OIDC map[string]any `json:"oidc"`
}

// authView converts the config to JSON for the console, removing secrets.
func authView(a config.Auth) authViews {
	var out authViews
	b, _ := json.Marshal(a)
	var m map[string]any
	_ = json.Unmarshal(b, &m)

	ldap, _ := m["ldap"].(map[string]any)
	if ldap == nil {
		ldap = map[string]any{}
	}
	ldap["bind_password"] = ""
	ldap["bind_password_set"] = a.LDAP.BindPassword != ""
	delete(ldap, "bind_password_clear")

	oidc, _ := m["oidc"].(map[string]any)
	if oidc == nil {
		oidc = map[string]any{}
	}
	oidc["client_secret"] = ""
	oidc["client_secret_set"] = a.OIDC.ClientSecret != ""
	delete(oidc, "client_secret_clear")

	out.LDAP = ldap
	out.OIDC = oidc
	return out
}

func authEvent(a config.Auth) string {
	var parts []string
	if a.LDAP.Enabled {
		parts = append(parts, "AD/LDAP")
	}
	if a.OIDC.Enabled {
		parts = append(parts, "OIDC SSO")
	}
	if len(parts) == 0 {
		return "外部认证已关闭"
	}
	return "外部认证已更新：" + strings.Join(parts, " + ")
}
