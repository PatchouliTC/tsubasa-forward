// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

type command struct {
	path                         string
	check, checkRuntime, version bool
}

func parseCommand(fs *flag.FlagSet, args []string) (command, error) {
	var c command
	fs.StringVar(&c.path, "config", "config.toml", "path to the TOML configuration")
	fs.BoolVar(&c.check, "check", false, "show the resolved plan without network access")
	fs.BoolVar(&c.checkRuntime, "check-runtime", false, "resolve hubs and check all local binds without connecting")
	fs.BoolVar(&c.version, "version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	if fs.NArg() != 0 || strings.TrimSpace(c.path) == "" {
		return c, errors.New("expected a nonempty -config path and no positional arguments")
	}
	if c.check && c.checkRuntime || c.version && (c.check || c.checkRuntime) {
		return c, errors.New("choose one of -version, -check or -check-runtime")
	}
	return c, nil
}

// Stat and read the same descriptor. Never return a decoder error containing
// source text: malformed TOML may contain a password.
func loadPlan(path string, offline bool) (*configPlan, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("expected a regular configuration file")
	}
	const maxSize = 1 << 20
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSize {
		return nil, errors.New("configuration exceeds 1 MiB")
	}
	var raw rawConfig
	err = toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&raw)
	if err != nil {
		var de *toml.DecodeError
		if errors.As(err, &de) {
			r, c := de.Position()
			return nil, fmt.Errorf("invalid TOML, unknown field or wrong type at %d:%d; use [[session]] and [[forward]]", r, c)
		}
		return nil, errors.New("invalid configuration; migrate to [[session]] and [[forward]]")
	}
	return compilePlan(raw, path, offline, runtime.GOOS == "windows" || st.Mode().Perm()&0077 == 0)
}

func (p *configPlan) print(w io.Writer) {
	fmt.Fprintf(w, "configuration OK (offline; no network or authentication attempted): sessions=%d forwards=%d global_tcp=%d global_udp=%d\n", len(p.groups), len(p.rules), p.tcp, p.udp)
	for _, g := range p.groups {
		o := g.opts
		fmt.Fprintf(w, "session %s: server=%s required=%t transport=%s paths=%d obfs=%t packet=%t fec=%t stream-window=%s conn-window=%s send-buffer=%s tcp=%d udp=%d\n", g.name, o.server, g.required, o.transport, o.paths, o.obfs, o.tunAddr != "", o.fec.Enabled, o.streamWindow, o.connWindow, o.sendBuffer, o.max, o.maxFlows)
		if len(o.maps) == 0 {
			fmt.Fprintln(w, "  standby: no forwards; session will still connect")
		}
		if p.credentials[g.name] == "" {
			fmt.Fprintf(w, "warning: %s needs a nonempty password environment variable before startup: %s\n", g.name, o.passwordEnv)
		}
	}
	for _, b := range p.rules {
		m := b.rule
		fmt.Fprintf(w, "forward %s: session=%s %s %s -> %s mode=%s idle=%s limit=%d\n", m.name, b.group.name, m.network, m.listen, m.target, m.mode, m.idle, m.limit)
		if m.mode == "auto" && b.group.opts.tunAddr == "" {
			fmt.Fprintln(w, "  warning: no Packet fallback address")
		}
	}
}
