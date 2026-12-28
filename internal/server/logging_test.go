package server_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestLoggingSettingsRoundTrip(t *testing.T) {
	h := testHandler(t)

	rec := doReq(h, "GET", "/api/v1/logging/settings", "", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("logging settings without login: %d", rec.Code)
	}

	rec = doReq(h, "POST", "/api/v1/login", `{"username":"admin","password":"admin"}`, "", nil)
	if rec.Code != 200 {
		t.Fatalf("login: %d %s", rec.Code, rec.Body.String())
	}
	ck := cookieFrom(rec)

	rec = doReq(h, "GET", "/api/v1/logging/settings", "", ck, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"source":"default"`) {
		t.Fatalf("default logging settings: %d %s", rec.Code, rec.Body.String())
	}

	bad := `{"level":"debug","syslog":{"enabled":true,"network":"udp","address":"bad"}}`
	rec = doReq(h, "PUT", "/api/v1/logging/settings", bad, ck, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid syslog config should be rejected: %d %s", rec.Code, rec.Body.String())
	}

	good := `{"level":"debug","syslog":{"enabled":false,"network":"udp","format":"rfc5424","facility":"local0","tag":"rackauto","level":"","timeout_sec":5}}`
	rec = doReq(h, "PUT", "/api/v1/logging/settings", good, ck, nil)
	if rec.Code != 200 {
		t.Fatalf("save logging config: %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["source"] != "db" || out["level"] != "debug" {
		t.Fatalf("saved logging config: %v", out)
	}
	syslog, _ := out["syslog"].(map[string]any)
	if syslog["enabled"] != false || syslog["level"] != "debug" {
		t.Fatalf("syslog section: %v", syslog)
	}

	rec = doReq(h, "DELETE", "/api/v1/logging/settings", "", ck, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"source":"default"`) {
		t.Fatalf("reset logging settings: %d %s", rec.Code, rec.Body.String())
	}
}