package config

import (
	"strings"
)

// Logging controls application log output and optional external syslog
// forwarding. Changes made in the console are stored in SQLite and override
// this YAML section.
type Logging struct {
	Level  string `yaml:"level" json:"level"` // debug | info | warn | error
	Syslog Syslog `yaml:"syslog" json:"syslog"`
}

// Syslog configures the external syslog sink (RFC 5424 / RFC 3164).
type Syslog struct {
	Enabled            bool   `yaml:"enabled" json:"enabled"`
	Network            string `yaml:"network" json:"network"` // udp | tcp | tls
	Address            string `yaml:"address" json:"address"` // host:port
	Format             string `yaml:"format" json:"format"`   // rfc5424 | rfc3164
	Facility           string `yaml:"facility" json:"facility"`
	Tag                string `yaml:"tag" json:"tag"`
	Level              string `yaml:"level" json:"level"` // empty = Logging.Level
	InsecureSkipVerify bool   `yaml:"insecure_skip_verify" json:"insecure_skip_verify"`
	TimeoutSec         int    `yaml:"timeout_sec" json:"timeout_sec"`
}

// Normalize fills defaults and canonicalizes level/network/format names.
func (l *Logging) Normalize() {
	l.Level = NormalizeLogLevel(l.Level, "info")
	s := &l.Syslog
	s.Network = strings.ToLower(strings.TrimSpace(s.Network))
	if s.Network == "" {
		s.Network = "udp"
	}
	if s.Network == "tls+tcp" || s.Network == "tcps" {
		s.Network = "tls"
	}
	s.Address = strings.TrimSpace(s.Address)
	s.Format = strings.ToLower(strings.TrimSpace(s.Format))
	if s.Format == "" {
		s.Format = "rfc5424"
	}
	s.Facility = strings.ToLower(strings.TrimSpace(s.Facility))
	if s.Facility == "" {
		s.Facility = "local0"
	}
	s.Tag = strings.TrimSpace(s.Tag)
	if s.Tag == "" {
		s.Tag = "rackauto"
	}
	s.Level = NormalizeLogLevel(s.Level, l.Level)
	if s.TimeoutSec <= 0 {
		s.TimeoutSec = 5
	}
}

// NormalizeLogLevel accepts debug/info/warn/error (and common aliases) and
// returns fallback when the value is empty or unknown.
func NormalizeLogLevel(v, fallback string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "debug", "trace":
		return "debug"
	case "info", "notice":
		return "info"
	case "warn", "warning":
		return "warn"
	case "error", "err", "fatal", "critical", "crit", "alert", "emerg":
		return "error"
	}
	return fallback
}