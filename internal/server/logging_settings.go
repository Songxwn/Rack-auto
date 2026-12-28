package server

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Songxwn/Rack-auto/internal/config"
	"github.com/Songxwn/Rack-auto/internal/logging"
)

const loggingSettingsKey = "logging_config"

// effectiveLogging returns the DB override, else the YAML section, plus the
// source name shown in the console.
func (s *Server) effectiveLogging() (config.Logging, string) {
	if s.Store != nil {
		if raw := strings.TrimSpace(s.Store.Setting(loggingSettingsKey, "")); raw != "" {
			var l config.Logging
			if err := json.Unmarshal([]byte(raw), &l); err == nil {
				l.Normalize()
				return l, "db"
			}
		}
	}
	l := s.Cfg.Logging
	l.Normalize()
	var def config.Logging
	def.Normalize()
	if l == def {
		return l, "default"
	}
	return l, "yaml"
}

func (s *Server) getLoggingSettings(w http.ResponseWriter, _ *http.Request) {
	l, source := s.effectiveLogging()
	writeJSON(w, 200, map[string]any{
		"source": source,
		"level":  l.Level,
		"syslog": l.Syslog,
	})
}

func (s *Server) putLoggingSettings(w http.ResponseWriter, r *http.Request) {
	var in config.Logging
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	in.Normalize()
	if err := logging.Validate(in); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	b, err := json.Marshal(in)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if err := s.Store.SetSetting(loggingSettingsKey, string(b)); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if err := logging.Setup(in); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	s.Store.AddEvent("info", loggingEvent(in), "")
	s.getLoggingSettings(w, r)
}

func (s *Server) resetLoggingSettings(w http.ResponseWriter, r *http.Request) {
	l := s.Cfg.Logging
	l.Normalize()
	if err := logging.Validate(l); err != nil {
		http.Error(w, "YAML logging config is invalid: "+err.Error(), 400)
		return
	}
	if err := s.Store.SetSetting(loggingSettingsKey, ""); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if err := logging.Setup(l); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	s.Store.AddEvent("info", "日志设置已恢复为配置文件", "")
	s.getLoggingSettings(w, r)
}

func loggingEvent(l config.Logging) string {
	msg := "日志设置已更新：level=" + l.Level
	if l.Syslog.Enabled {
		msg += "，syslog=" + l.Syslog.Network + "://" + l.Syslog.Address
	} else {
		msg += "，syslog=off"
	}
	return msg
}