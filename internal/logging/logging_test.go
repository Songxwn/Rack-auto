package logging

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Songxwn/Rack-auto/internal/config"
)

func TestParseLevel(t *testing.T) {
	for in, want := range map[string]Level{
		"debug": LevelDebug, "trace": LevelDebug, "INFO": LevelInfo, "notice": LevelInfo,
		"warning": LevelWarn, "warn": LevelWarn, "err": LevelError, "error": LevelError,
	} {
		got, err := ParseLevel(in)
		if err != nil || got != want {
			t.Fatalf("ParseLevel(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := ParseLevel("loud"); err == nil {
		t.Fatal("unknown level should fail")
	}
}

func validSyslogCfg() config.Logging {
	return config.Logging{
		Level: "info",
		Syslog: config.Syslog{
			Enabled: true, Network: "udp", Address: "10.0.0.10:514",
			Format: "rfc5424", Facility: "local0", Tag: "rackauto",
			Level: "info", TimeoutSec: 5,
		},
	}
}

func TestValidate(t *testing.T) {
	if err := Validate(validSyslogCfg()); err != nil {
		t.Fatal(err)
	}
	if err := Validate(config.Logging{Level: "info"}); err != nil {
		t.Fatalf("disabled syslog must be valid: %v", err)
	}
	bad := []func(*config.Logging){
		func(c *config.Logging) { c.Syslog.Network = "icmp" },
		func(c *config.Logging) { c.Syslog.Address = "nohost" },
		func(c *config.Logging) { c.Syslog.Address = "10.0.0.1:99999" },
		func(c *config.Logging) { c.Syslog.Format = "json" },
		func(c *config.Logging) { c.Syslog.Facility = "bogus" },
		func(c *config.Logging) { c.Syslog.Tag = "two words" },
		func(c *config.Logging) { c.Syslog.TimeoutSec = 99 },
	}
	for i, mutate := range bad {
		c := validSyslogCfg()
		mutate(&c)
		if err := Validate(c); err == nil {
			t.Fatalf("case %d should be rejected: %+v", i, c.Syslog)
		}
	}
}

func TestFormatLine(t *testing.T) {
	sink, err := newSyslogSink(validSyslogCfg().Syslog, LevelInfo)
	if err != nil {
		t.Fatal(err)
	}
	sink.host = "host1"
	sink.pid = 42
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

	got := sink.formatLine(entry{at: at, level: LevelInfo, msg: "hello\nworld"})
	want := "<134>1 2026-12-28T10:00:00.000Z host1 rackauto 42 - - hello world\n"
	if got != want {
		t.Fatalf("rfc5424:\n got %q\nwant %q", got, want)
	}

	sink.format = "rfc3164"
	got = sink.formatLine(entry{at: at, level: LevelError, msg: "boom"})
	want = "<131>Dec 28 10:00:00 host1 rackauto[42]: boom\n"
	if got != want {
		t.Fatalf("rfc3164:\n got %q\nwant %q", got, want)
	}
}

func TestSyslogUDPLive(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()

	cfg := validSyslogCfg()
	cfg.Level = "warn"
	cfg.Syslog.Address = pc.LocalAddr().String()
	cfg.Syslog.Level = "warn"
	cfg.Syslog.TimeoutSec = 2
	if err := Setup(cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = Setup(config.Logging{})
		Close()
	})

	Infof("info-ignored")
	Debugf("debug-ignored")
	Warnf("warn-visible %d", 1)
	Errorf("error-visible")
	Event("warn", "event-visible", "m1")

	got := map[string]string{}
	deadline := time.Now().Add(3 * time.Second)
	buf := make([]byte, 8192)
	for len(got) < 3 && time.Now().Before(deadline) {
		_ = pc.SetReadDeadline(deadline)
		n, _, err := pc.ReadFrom(buf)
		if err != nil {
			break
		}
		line := string(buf[:n])
		for _, key := range []string{"warn-visible", "error-visible", "event-visible", "info-ignored", "debug-ignored"} {
			if strings.Contains(line, key) {
				got[key] = line
			}
		}
	}
	for _, want := range []string{"warn-visible", "error-visible", "event-visible"} {
		if _, ok := got[want]; !ok {
			t.Fatalf("did not receive %q, got %v", want, got)
		}
	}
	for _, unwanted := range []string{"info-ignored", "debug-ignored"} {
		if _, ok := got[unwanted]; ok {
			t.Fatalf("filtered message %q was forwarded: %v", unwanted, got[unwanted])
		}
	}
	if !strings.Contains(got["warn-visible"], "<132>1 ") {
		t.Fatalf("warn PRI wrong: %q", got["warn-visible"])
	}
	if !strings.Contains(got["error-visible"], "<131>1 ") {
		t.Fatalf("error PRI wrong: %q", got["error-visible"])
	}
	if !strings.Contains(got["event-visible"], "[event m1] event-visible") {
		t.Fatalf("event prefix missing: %q", got["event-visible"])
	}
}