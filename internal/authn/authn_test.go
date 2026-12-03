package authn

import (
	"strings"
	"testing"

	"github.com/Songxwn/Rack-auto/internal/config"
)

func TestAllowlist(t *testing.T) {
	free := newAllowlist(nil, nil, "")
	if !free.permits([]string{"alice"}, nil) {
		t.Fatal("empty allowlist should allow any authenticated user")
	}

	byUser := newAllowlist([]string{"Alice", "bob"}, nil, "")
	if !byUser.permits([]string{"alice"}, nil) {
		t.Fatal("allowed user should match case-insensitively")
	}
	if byUser.permits([]string{"carol"}, nil) {
		t.Fatal("unknown user should be denied")
	}

	byGroup := newAllowlist(nil, []string{"CN=Rackauto,OU=Groups,DC=example,DC=com"}, "")
	groups := []string{"cn=rackauto,ou=groups,dc=example,dc=com"}
	if !byGroup.permits([]string{"alice"}, groups) {
		t.Fatal("group DN should match case-insensitively")
	}
	if byGroup.permits([]string{"alice"}, []string{"CN=Other,DC=example,DC=com"}) {
		t.Fatal("unrelated group should be denied")
	}

	required := newAllowlist(nil, nil, "Rack Admins")
	if !required.permits([]string{"alice"}, []string{"rack admins"}) {
		t.Fatal("required group should match")
	}
	if required.permits([]string{"alice"}, nil) {
		t.Fatal("missing required group should be denied")
	}

	both := newAllowlist([]string{"alice"}, []string{"Rack Admins"}, "")
	if both.permits([]string{"alice"}, []string{"Other"}) {
		t.Fatal("allowed_groups should still be required")
	}
}

func TestNewLDAPValidation(t *testing.T) {
	base := config.LDAPAuth{
		Enabled:    true,
		URL:        "ldaps://dc.example.com:636",
		BindDN:     "CN=svc,DC=example,DC=com",
		BaseDN:     "OU=Users,DC=example,DC=com",
		UserFilter: "(sAMAccountName=%s)",
	}
	if _, err := newLDAP(base); err != nil {
		t.Fatalf("valid AD config: %v", err)
	}

	bad := base
	bad.UserFilter = "(sAMAccountName=*)"
	if _, err := newLDAP(bad); err == nil {
		t.Fatal("filter without a placeholder must be rejected")
	}

	bad = base
	bad.URL = "http://dc.example.com"
	if _, err := newLDAP(bad); err == nil {
		t.Fatal("non-LDAP URL must be rejected")
	}

	bad = base
	bad.BaseDN = ""
	if _, err := newLDAP(bad); err == nil {
		t.Fatal("missing base_dn must be rejected")
	}

	direct := config.LDAPAuth{Enabled: true, URL: "ldaps://dc.example.com", UserDN: "%s@example.com"}
	if _, err := newLDAP(direct); err != nil {
		t.Fatalf("direct bind config: %v", err)
	}
	direct.UserDN = "user"
	if _, err := newLDAP(direct); err == nil {
		t.Fatal("user_dn without a placeholder must be rejected")
	}
	direct.UserDN = "%s%s"
	if _, err := newLDAP(direct); err == nil {
		t.Fatal("user_dn with two placeholders must be rejected")
	}
}

func TestEscapeDN(t *testing.T) {
	got := escapeDN(`a,b+c"d\e`)
	for _, want := range []string{`\,`, `\+`, `\"`, `\\`} {
		if !strings.Contains(got, want) {
			t.Fatalf("escapeDN(%q) = %q, missing %q", `a,b+c"d\e`, got, want)
		}
	}
}

func TestGroupClaim(t *testing.T) {
	m := map[string]any{
		"groups":   []any{"Rack Admins", "ops"},
		"csv":      "a, b;c",
		"one":      "solo",
		"non-list": 42,
	}
	if got := groupClaim(m, "groups"); len(got) != 2 || got[0] != "Rack Admins" {
		t.Fatalf("groups: %v", got)
	}
	if got := groupClaim(m, "csv"); len(got) != 3 {
		t.Fatalf("csv: %v", got)
	}
	if got := groupClaim(m, "one"); len(got) != 1 || got[0] != "solo" {
		t.Fatalf("one: %v", got)
	}
	if got := groupClaim(m, "non-list"); got != nil {
		t.Fatalf("non-list: %v", got)
	}
	if got := stringClaim(m, "one"); got != "solo" {
		t.Fatalf("stringClaim: %q", got)
	}
}
