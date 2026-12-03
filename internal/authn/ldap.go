package authn

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/go-ldap/ldap/v3"

	"github.com/Songxwn/Rack-auto/internal/config"
)

// LDAP authenticates users with an AD or OpenLDAP bind.
type LDAP struct {
	cfg config.LDAPAuth
	tls *tls.Config
}

func newLDAP(c config.LDAPAuth) (*LDAP, error) {
	raw := strings.TrimSpace(c.URL)
	if raw == "" {
		return nil, fmt.Errorf("url is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("parse url: %w", err)
	}
	if u.Scheme != "ldap" && u.Scheme != "ldaps" {
		return nil, fmt.Errorf("url must start with ldap:// or ldaps://")
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("url has no host")
	}
	if c.UserDN != "" {
		if strings.Count(c.UserDN, "%s") != 1 {
			return nil, fmt.Errorf("user_dn must contain exactly one %%s")
		}
	} else {
		if strings.TrimSpace(c.BindDN) == "" {
			return nil, fmt.Errorf("bind_dn is required when user_dn is empty")
		}
		if strings.TrimSpace(c.BaseDN) == "" {
			return nil, fmt.Errorf("base_dn is required when user_dn is empty")
		}
		if strings.Count(c.UserFilter, "%s") != 1 {
			return nil, fmt.Errorf("user_filter must contain exactly one %%s")
		}
	}
	// The local admin stays available; LDAP is an additional login path.
	return &LDAP{
		cfg: c,
		tls: &tls.Config{
			ServerName:         u.Hostname(),
			InsecureSkipVerify: c.InsecureSkipVerify,
			MinVersion:         tls.VersionTLS12,
		},
	}, nil
}

func (l *LDAP) dial() (*ldap.Conn, error) {
	timeout := time.Duration(l.cfg.TimeoutSec) * time.Second
	opts := []ldap.DialOpt{ldap.DialWithDialer(&net.Dialer{Timeout: timeout})}
	if strings.HasPrefix(strings.ToLower(l.cfg.URL), "ldaps://") {
		opts = append(opts, ldap.DialWithTLSConfig(l.tls))
	}
	conn, err := ldap.DialURL(l.cfg.URL, opts...)
	if err != nil {
		return nil, err
	}
	conn.SetTimeout(timeout)
	if l.cfg.StartTLS {
		if err := conn.StartTLS(l.tls); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}
	return conn, nil
}

// Authenticate validates username/password and returns the mapped identity.
func (l *LDAP) Authenticate(_ context.Context, username, password string) (Result, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return Result{}, ErrInvalid
	}
	conn, err := l.dial()
	if err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer conn.Close()

	if l.cfg.BindDN != "" {
		if err := conn.Bind(l.cfg.BindDN, l.cfg.BindPassword); err != nil {
			return Result{}, fmt.Errorf("%w: service bind: %v", ErrUnavailable, err)
		}
	}

	var entry *ldap.Entry
	if l.cfg.UserDN != "" {
		entry = &ldap.Entry{DN: strings.ReplaceAll(l.cfg.UserDN, "%s", escapeDN(username))}
	} else {
		entry, err = l.searchUser(conn, username)
		if err != nil {
			return Result{}, err
		}
	}

	groups := entry.GetAttributeValues("memberOf")
	allowed := newAllowlist(l.cfg.AllowedUsers, l.cfg.AllowedGroups, l.cfg.RequiredGroup)
	ids := []string{username, entry.DN, entry.GetAttributeValue(l.cfg.EmailAttr), entry.GetAttributeValue(l.cfg.UsernameAttr)}

	if l.cfg.UserDN != "" {
		// Direct-DN mode binds first, then may read memberOf as the user.
		if err := conn.Bind(entry.DN, password); err != nil {
			return Result{}, bindError(err)
		}
		if (l.cfg.RequiredGroup != "" || len(l.cfg.AllowedGroups) > 0) && len(groups) == 0 {
			groups = searchMemberOf(conn, entry.DN, l.cfg.TimeoutSec)
		}
		if allowed.restricted() && !allowed.permits(ids, groups) {
			return Result{}, ErrNotAllowed
		}
	} else {
		if allowed.restricted() && !allowed.permits(ids, groups) {
			return Result{}, ErrNotAllowed
		}
		if err := conn.Bind(entry.DN, password); err != nil {
			return Result{}, bindError(err)
		}
	}

	name := strings.TrimSpace(entry.GetAttributeValue(l.cfg.UsernameAttr))
	if name == "" {
		name = username
	}
	return Result{
		Username:    name,
		DisplayName: entry.GetAttributeValue(l.cfg.DisplayNameAttr),
		Email:       entry.GetAttributeValue(l.cfg.EmailAttr),
		Subject:     entry.DN,
		Groups:      groups,
	}, nil
}

func (l *LDAP) searchUser(conn *ldap.Conn, username string) (*ldap.Entry, error) {
	filter := strings.ReplaceAll(l.cfg.UserFilter, "%s", ldap.EscapeFilter(username))
	res, err := conn.Search(&ldap.SearchRequest{
		BaseDN:       l.cfg.BaseDN,
		Scope:        ldap.ScopeWholeSubtree,
		DerefAliases: ldap.NeverDerefAliases,
		SizeLimit:    2,
		TimeLimit:    l.cfg.TimeoutSec,
		Filter:       filter,
		Attributes:   l.attributes(),
	})
	if err != nil {
		return nil, fmt.Errorf("%w: search: %v", ErrUnavailable, err)
	}
	switch len(res.Entries) {
	case 0:
		return nil, ErrInvalid
	case 1:
		return res.Entries[0], nil
	default:
		return nil, fmt.Errorf("%w: username matches more than one entry", ErrInvalid)
	}
}

func (l *LDAP) attributes() []string {
	attrs := []string{"memberOf", l.cfg.UsernameAttr, l.cfg.DisplayNameAttr, l.cfg.EmailAttr}
	var out []string
	seen := map[string]bool{}
	for _, a := range attrs {
		a = strings.TrimSpace(a)
		if a == "" || seen[strings.ToLower(a)] {
			continue
		}
		seen[strings.ToLower(a)] = true
		out = append(out, a)
	}
	return out
}

func searchMemberOf(conn *ldap.Conn, dn string, timeoutSec int) []string {
	res, err := conn.Search(&ldap.SearchRequest{
		BaseDN:       dn,
		Scope:        ldap.ScopeBaseObject,
		DerefAliases: ldap.NeverDerefAliases,
		SizeLimit:    1,
		TimeLimit:    timeoutSec,
		Filter:       "(objectClass=*)",
		Attributes:   []string{"memberOf"},
	})
	if err != nil || len(res.Entries) == 0 {
		return nil
	}
	return res.Entries[0].GetAttributeValues("memberOf")
}

func bindError(err error) error {
	var le *ldap.Error
	if errors.As(err, &le) && le.ResultCode == ldap.LDAPResultInvalidCredentials {
		return ErrInvalid
	}
	return fmt.Errorf("%w: bind: %v", ErrUnavailable, err)
}

// escapeDN escapes an RDN value for direct-DN templates.
func escapeDN(s string) string {
	r := strings.NewReplacer(
		`\`, `\\`,
		`,`, `\,`,
		`+`, `\+`,
		`"`, `\"`,
		`<`, `\<`,
		`>`, `\>`,
		`;`, `\;`,
		`=`, `\=`,
		`#`, `\#`,
	)
	return r.Replace(strings.TrimSpace(s))
}
