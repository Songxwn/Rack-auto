// Package logging provides leveled application logging and optional
// forwarding to an external syslog server (RFC 5424 or RFC 3164).
package logging

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Songxwn/Rack-auto/internal/config"
)

// Level is the application log level.
type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "DEBUG"
	case LevelWarn:
		return "WARN"
	case LevelError:
		return "ERROR"
	default:
		return "INFO"
	}
}

// severity maps application levels to syslog severities (RFC 5424 §6.2.1).
func (l Level) severity() int {
	switch l {
	case LevelDebug:
		return 7
	case LevelWarn:
		return 4
	case LevelError:
		return 3
	default:
		return 6
	}
}

// ParseLevel parses debug / info / warn / error (plus common aliases).
func ParseLevel(s string) (Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug", "trace":
		return LevelDebug, nil
	case "info", "notice", "":
		return LevelInfo, nil
	case "warn", "warning":
		return LevelWarn, nil
	case "error", "err", "fatal", "critical", "crit", "alert", "emerg":
		return LevelError, nil
	}
	return LevelInfo, fmt.Errorf("unknown log level %q (use debug, info, warn or error)", s)
}

var facilities = map[string]int{
	"kern": 0, "user": 1, "mail": 2, "daemon": 3, "auth": 4, "syslog": 5,
	"lpr": 6, "news": 7, "uucp": 8, "cron": 9, "authpriv": 10, "ftp": 11,
	"local0": 16, "local1": 17, "local2": 18, "local3": 19,
	"local4": 20, "local5": 21, "local6": 22, "local7": 23,
}

func facilityCode(s string) (int, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if n, ok := facilities[s]; ok {
		return n, nil
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 0 && n <= 23 {
		return n, nil
	}
	return 0, fmt.Errorf("unknown syslog facility %q (use kern, user, daemon, local0..local7, ...)", s)
}

// Validate checks a normalized logging config without opening any sockets.
func Validate(c config.Logging) error {
	c.Normalize()
	if _, err := ParseLevel(c.Level); err != nil {
		return err
	}
	s := c.Syslog
	if !s.Enabled {
		return nil
	}
	switch s.Network {
	case "udp", "tcp", "tls":
	default:
		return fmt.Errorf("syslog network must be udp, tcp or tls (got %q)", s.Network)
	}
	if s.Address == "" {
		return fmt.Errorf("syslog address is required when syslog is enabled (host:port)")
	}
	host, port, err := net.SplitHostPort(s.Address)
	if err != nil || host == "" || port == "" {
		return fmt.Errorf("syslog address must be host:port (got %q)", s.Address)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("syslog address has an invalid port: %q", s.Address)
	}
	switch s.Format {
	case "rfc5424", "rfc3164":
	default:
		return fmt.Errorf("syslog format must be rfc5424 or rfc3164 (got %q)", s.Format)
	}
	if _, err := facilityCode(s.Facility); err != nil {
		return err
	}
	if s.Tag == "" || strings.ContainsAny(s.Tag, " \t\r\n") {
		return fmt.Errorf("syslog tag must be a non-empty single word")
	}
	if _, err := ParseLevel(s.Level); err != nil {
		return fmt.Errorf("syslog level: %w", err)
	}
	if s.TimeoutSec < 1 || s.TimeoutSec > 60 {
		return fmt.Errorf("syslog timeout_sec must be between 1 and 60")
	}
	return nil
}

type entry struct {
	at    time.Time
	level Level
	msg   string
}

type syslogSink struct {
	network  string
	address  string
	format   string
	facility int
	tag      string
	min      Level
	insecure bool
	timeout  time.Duration
	host     string
	pid      int

	ch   chan entry
	done chan struct{}
	wmu  sync.RWMutex
	dead bool
	once sync.Once

	dropped atomic.Uint64
}

func newSyslogSink(c config.Syslog, min Level) (*syslogSink, error) {
	fac, err := facilityCode(c.Facility)
	if err != nil {
		return nil, err
	}
	return &syslogSink{
		network:  c.Network,
		address:  c.Address,
		format:   c.Format,
		facility: fac,
		tag:      c.Tag,
		min:      min,
		insecure: c.InsecureSkipVerify,
		timeout:  time.Duration(c.TimeoutSec) * time.Second,
		host:     hostname(),
		pid:      os.Getpid(),
		ch:       make(chan entry, 512),
		done:     make(chan struct{}),
	}, nil
}

func (s *syslogSink) start() { go s.run() }

func (s *syslogSink) run() {
	defer close(s.done)
	for e := range s.ch {
		s.send(e)
	}
}

func (s *syslogSink) enqueue(e entry) {
	s.wmu.RLock()
	defer s.wmu.RUnlock()
	if s.dead {
		return
	}
	select {
	case s.ch <- e:
	default:
		s.dropped.Add(1)
	}
}

func (s *syslogSink) close() {
	s.once.Do(func() {
		s.wmu.Lock()
		s.dead = true
		close(s.ch)
		s.wmu.Unlock()
		select {
		case <-s.done:
		case <-time.After(1500 * time.Millisecond):
		}
	})
}

func (s *syslogSink) send(e entry) {
	dialer := &net.Dialer{Timeout: s.timeout}
	var conn net.Conn
	var err error
	if s.network == "tls" {
		conn, err = tls.DialWithDialer(dialer, "tcp", s.address, &tls.Config{
			InsecureSkipVerify: s.insecure,
			MinVersion:         tls.VersionTLS12,
		})
	} else {
		conn, err = dialer.Dial(s.network, s.address)
	}
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(s.timeout))
	_, _ = conn.Write([]byte(s.formatLine(e)))
}

func (s *syslogSink) formatLine(e entry) string {
	pri := s.facility*8 + e.level.severity()
	msg := sanitizeMessage(e.msg)
	host := s.host
	if host == "" {
		host = "-"
	}
	if s.format == "rfc3164" {
		// <PRI>Mmm dd hh:mm:ss HOSTNAME TAG[pid]: MSG
		return fmt.Sprintf("<%d>%s %s %s[%d]: %s\n", pri, e.at.Format(time.Stamp), host, s.tag, s.pid, msg)
	}
	// <PRI>1 TIMESTAMP HOSTNAME APP-NAME PROCID MSGID STRUCTURED-DATA MSG
	return fmt.Sprintf("<%d>1 %s %s %s %d - - %s\n", pri, e.at.Format("2006-01-02T15:04:05.000Z07:00"), host, s.tag, s.pid, msg)
}

func sanitizeMessage(msg string) string {
	msg = strings.NewReplacer("\r", " ", "\n", " ").Replace(msg)
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return "-"
	}
	if len(msg) > 8000 {
		msg = msg[:8000]
	}
	return msg
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return "-"
	}
	h = strings.TrimSpace(h)
	if h == "" || strings.ContainsAny(h, " \t\r\n") {
		return "-"
	}
	return h
}

// Logger is an application logger writing to stderr and optionally syslog.
type Logger struct {
	mu     sync.Mutex
	min    Level
	std    *log.Logger
	syslog *syslogSink
}

func newStdLogger(w io.Writer) *log.Logger {
	if w == nil {
		w = os.Stderr
	}
	return log.New(w, "rackauto ", log.LstdFlags)
}

var (
	gmu     sync.RWMutex
	current = &Logger{min: LevelInfo, std: newStdLogger(os.Stderr)}
)

func currentLogger() *Logger {
	gmu.RLock()
	defer gmu.RUnlock()
	return current
}

// Setup installs a new global logger. Invalid config returns an error and
// leaves the current logger untouched.
func Setup(cfg config.Logging) error {
	cfg.Normalize()
	if err := Validate(cfg); err != nil {
		return err
	}
	lv, err := ParseLevel(cfg.Level)
	if err != nil {
		return err
	}
	var sink *syslogSink
	if cfg.Syslog.Enabled {
		slv, err := ParseLevel(cfg.Syslog.Level)
		if err != nil {
			return err
		}
		sink, err = newSyslogSink(cfg.Syslog, slv)
		if err != nil {
			return err
		}
		sink.start()
	}
	l := &Logger{min: lv, std: newStdLogger(os.Stderr), syslog: sink}
	gmu.Lock()
	old := current
	current = l
	gmu.Unlock()
	if old != nil && old.syslog != nil {
		old.syslog.close()
	}
	return nil
}

// Close flushes and closes the syslog sink of the current logger.
func Close() {
	l := currentLogger()
	if l != nil && l.syslog != nil {
		l.syslog.close()
	}
}

// Std returns the local stderr writer for one line (used by tests).
func (l *Logger) logf(level Level, msg string) {
	if l == nil || level < l.min {
		return
	}
	l.mu.Lock()
	l.std.Printf("[%s] %s", level.String(), msg)
	l.mu.Unlock()
	if l.syslog != nil && level >= l.syslog.min {
		l.syslog.enqueue(entry{at: time.Now(), level: level, msg: msg})
	}
}

// Debugf logs at debug level.
func Debugf(format string, args ...any) {
	currentLogger().logf(LevelDebug, fmt.Sprintf(format, args...))
}

// Infof logs at info level.
func Infof(format string, args ...any) {
	currentLogger().logf(LevelInfo, fmt.Sprintf(format, args...))
}

// Warnf logs at warn level.
func Warnf(format string, args ...any) {
	currentLogger().logf(LevelWarn, fmt.Sprintf(format, args...))
}

// Errorf logs at error level.
func Errorf(format string, args ...any) {
	currentLogger().logf(LevelError, fmt.Sprintf(format, args...))
}

// Printf is an alias for Infof, matching the standard log package.
func Printf(format string, args ...any) {
	Infof(format, args...)
}

// Fatalf logs at error level, closes the logger and exits with status 1.
func Fatalf(format string, args ...any) {
	currentLogger().logf(LevelError, fmt.Sprintf(format, args...))
	Close()
	os.Exit(1)
}

// Event forwards a console event to syslog (never to stderr). The web event
// list is stored in SQLite separately.
func Event(level, message, machineID string) {
	l := currentLogger()
	if l == nil || l.syslog == nil {
		return
	}
	lv, err := ParseLevel(level)
	if err != nil {
		lv = LevelInfo
	}
	if lv < l.syslog.min {
		return
	}
	prefix := "[event] "
	if machineID != "" {
		prefix = "[event " + machineID + "] "
	}
	l.syslog.enqueue(entry{at: time.Now(), level: lv, msg: prefix + message})
}

// ErrDisabled is returned by helpers when syslog is not configured.
var ErrDisabled = errors.New("syslog disabled")
