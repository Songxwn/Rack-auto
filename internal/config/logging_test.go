package config

import "testing"

func TestLoggingDefaults(t *testing.T) {
	c := Default()
	if c.Logging.Level != "info" {
		t.Fatalf("level = %q", c.Logging.Level)
	}
	s := c.Logging.Syslog
	if s.Network != "udp" || s.Format != "rfc5424" || s.Facility != "local0" || s.Tag != "rackauto" {
		t.Fatalf("syslog defaults = %+v", s)
	}
	if s.Level != "info" || s.TimeoutSec != 5 || s.Enabled {
		t.Fatalf("syslog level/timeout/enabled = %+v", s)
	}
}

func TestLoggingNormalize(t *testing.T) {
	l := Logging{
		Level: "WARNING",
		Syslog: Syslog{
			Network:  "TCPS",
			Format:   "RFC3164",
			Facility: "LOCAL3",
			Tag:      "  my-rack  ",
			Level:    "trace",
			TimeoutSec: 0,
		},
	}
	l.Normalize()
	if l.Level != "warn" || l.Syslog.Level != "debug" {
		t.Fatalf("levels: %+v", l)
	}
	if l.Syslog.Network != "tls" || l.Syslog.Format != "rfc3164" || l.Syslog.Facility != "local3" || l.Syslog.Tag != "my-rack" {
		t.Fatalf("syslog: %+v", l.Syslog)
	}
	if l.Syslog.TimeoutSec != 5 {
		t.Fatalf("timeout = %d", l.Syslog.TimeoutSec)
	}
	if got := NormalizeLogLevel("nonsense", "info"); got != "info" {
		t.Fatalf("fallback = %q", got)
	}
}