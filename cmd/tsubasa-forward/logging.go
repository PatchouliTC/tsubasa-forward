// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
)

type logOptions struct {
	level, format, file string
	connections         bool
	interval            time.Duration
}

func (l *logOptions) flags(fs *flag.FlagSet) {
	fs.StringVar(&l.level, "log-level", "info", "debug, info, warn, error")
	fs.StringVar(&l.format, "log-format", "text", "text or json")
	fs.StringVar(&l.file, "log-file", "", "append to a private regular file (default stderr)")
	fs.BoolVar(&l.connections, "log-connections", false, "log accepted and completed connections at info level")
	fs.DurationVar(&l.interval, "stats-interval", 0, "application counters, 0 off, minimum 1s")
}
func (l logOptions) validate() error {
	switch l.level {
	case "debug", "info", "warn", "error":
	default:
		return errors.New("log-level must be debug, info, warn or error")
	}
	if l.format != "text" && l.format != "json" {
		return errors.New("log-format must be text or json")
	}
	if l.interval != 0 && l.interval < time.Second {
		return errors.New("stats-interval must be 0 or at least 1s")
	}
	return nil
}

// Swapping a sink waits for its last writer. SIGHUP also reopens a rotated file.
type sink struct {
	logger               *slog.Logger
	file                 *os.File
	connections, verbose bool
}

func (s sink) close() {
	if s.file != nil {
		s.file.Close()
	}
}
func prepareSink(o options) (sink, error) {
	var s sink
	var out io.Writer = os.Stderr
	if err := o.logOptions.validate(); err != nil {
		return s, err
	}
	if o.file != "" {
		if st, e := os.Lstat(o.file); e == nil && !st.Mode().IsRegular() {
			return s, errors.New("log-file must be a regular file, not a symlink or device")
		}
		f, e := os.OpenFile(o.file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if e != nil {
			return s, e
		}
		st, e := f.Stat()
		if e != nil || !st.Mode().IsRegular() || runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0 {
			f.Close()
			return s, errors.New("log-file must be private (chmod 600)")
		}
		if cfg, err := os.Stat(o.configPath); err == nil && os.SameFile(st, cfg) {
			f.Close()
			return s, errors.New("log-file cannot be the config file")
		}
		s.file = f
		out = f
	}
	level := slog.LevelInfo
	_ = level.UnmarshalText([]byte(o.level))
	opt := &slog.HandlerOptions{Level: level}
	var h slog.Handler = slog.NewTextHandler(out, opt)
	if o.format == "json" {
		h = slog.NewJSONHandler(out, opt)
	}
	s.logger = slog.New(h)
	s.connections = o.connections || o.verbose || level == slog.LevelDebug
	s.verbose = o.verbose || level == slog.LevelDebug
	return s, nil
}

type eventLog struct {
	mu      sync.RWMutex
	current sink
}

func (l *eventLog) swap(s sink) { l.mu.Lock(); defer l.mu.Unlock(); l.current.close(); l.current = s }
func (l *eventLog) emit(level slog.Level, msg string, args ...any) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	s := l.current
	if s.logger == nil {
		return
	}
	if (msg == "accepted" || msg == "closed") && !s.connections {
		return
	}
	if msg == "relay" && !s.verbose {
		return
	}
	s.logger.Log(nil, level, msg, args...)
}
func (l *eventLog) info(msg string, kv ...any)    { l.emit(slog.LevelInfo, msg, kv...) }
func (l *eventLog) warn(msg string, kv ...any)    { l.emit(slog.LevelWarn, msg, kv...) }
func (l *eventLog) failure(msg string, kv ...any) { l.emit(slog.LevelError, msg, kv...) }
func (l *eventLog) Write(p []byte) (int, error) {
	l.info("relay", "detail", strings.TrimSpace(string(p)))
	return len(p), nil
}
func (l *eventLog) ready(m mapping) {
	l.info(fmt.Sprintf("ready: %s", m.name), "network", m.network, "listen", m.listen, "mode", m.mode, "limit", m.limit)
}
