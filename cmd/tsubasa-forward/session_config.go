// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/AFK-in-RL/tsubasa/relay"
)

// The decoder writes only to the raw spec. Nil means inherit, never false or zero.
type rawConfig struct {
	Global  limits `toml:"global"`
	Logging struct {
		Level       *string `toml:"level"`
		Format      *string `toml:"format"`
		File        string  `toml:"file"`
		Connections bool    `toml:"connections"`
		Interval    *string `toml:"stats-interval"`
	} `toml:"logging"`
	Defaults sessionDefaults `toml:"defaults"`
	Sessions []sessionSpec   `toml:"session"`
	Forwards []forwardSpec   `toml:"forward"`
}

type limits struct {
	TCP *int `toml:"max-conns"`
	UDP *int `toml:"max-flows"`
}
type flowDefaults struct {
	Mode *string `toml:"mode"`
	Idle *string `toml:"idle-timeout"`
}
type sessionDefaults struct {
	Startup   *string      `toml:"startup-timeout"`
	Keepalive *string      `toml:"keepalive"`
	Report    *string      `toml:"report"`
	TCP       flowDefaults `toml:"tcp"`
	UDP       flowDefaults `toml:"udp"`
	Wire      struct {
		Transport *string `toml:"transport"`
		Paths     *int    `toml:"paths"`
		MTU       *int    `toml:"mtu"`
		Calibrate *bool   `toml:"calibrate"`
		PMTU      *bool   `toml:"pmtu"`
		Window    *string `toml:"window"`
		Policy    *string `toml:"policy"`
		Obfs      *bool   `toml:"obfs"`
	} `toml:"wire"`
	Stream struct {
		Window *string `toml:"window"`
		Conn   *string `toml:"conn-window"`
		Send   *string `toml:"send-buffer"`
		Tail   *bool   `toml:"tail-repair"`
		Rate   *string `toml:"max-rate"`
	} `toml:"stream"`
	Packet struct {
		Addr    *string `toml:"tun-addr"`
		DNS     *string `toml:"dns"`
		MTU     *int    `toml:"mtu"`
		Timeout *string `toml:"timeout"`
		Reorder *bool   `toml:"reorder"`
		Depth   *int    `toml:"reorder-depth"`
		Hold    *string `toml:"reorder-hold"`
		CC      *bool   `toml:"cc"`
	} `toml:"packet"`
	FEC struct {
		Enabled *bool    `toml:"enabled"`
		Gen     *int     `toml:"gen"`
		Min     *int     `toml:"min"`
		Max     *int     `toml:"max"`
		Target  *float64 `toml:"target"`
		HARQ    *bool    `toml:"harq"`
	} `toml:"fec"`
}
type sessionSpec struct {
	Name     string  `toml:"name"`
	Server   string  `toml:"server"`
	Password *string `toml:"password"`
	Env      *string `toml:"password-env"`
	Required *bool   `toml:"required"`
	MaxConns *int    `toml:"max-conns"`
	MaxFlows *int    `toml:"max-flows"`
	sessionDefaults
}
type forwardSpec struct {
	Name     string  `toml:"name"`
	Session  string  `toml:"session"`
	Network  *string `toml:"network"`
	Listen   string  `toml:"listen"`
	Target   string  `toml:"target"`
	Mode     *string `toml:"mode"`
	Idle     *string `toml:"idle-timeout"`
	MaxConns *int    `toml:"max-conns"`
	MaxFlows *int    `toml:"max-flows"`
}

// Plans are immutable after compilation. Runtime capability and admission
// checks belong to the selected client, not the configuration compiler.
type configPlan struct {
	configPath string
	logging    logOptions
	byName     map[string]*sessionPlan
	tcp, udp   int
	groups     []*sessionPlan
	rules      []boundRule
	// Keep secrets outside the session views referenced by individual rules.
	credentials map[string]string
}
type sessionPlan struct {
	name     string
	required bool
	opts     options
}
type boundRule struct {
	group *sessionPlan
	rule  mapping
}

var validID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
var validEnv = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func pick[T any](fallback T, values ...*T) T {
	for _, v := range values {
		if v != nil {
			return *v
		}
	}
	return fallback
}
func validLimit(n int) bool { return n > 0 && n <= 65535 }
func (s sessionSpec) resolve(d sessionDefaults, p *configPlan, private, offline bool) (options, error) {
	o := options{
		sessionName: s.Name,
		server:      s.Server,
		paths:       pick(1, s.Wire.Paths, d.Wire.Paths),
		obfs:        pick(false, s.Wire.Obfs, d.Wire.Obfs),
		max:         pick(p.tcp, s.MaxConns),
		maxFlows:    pick(p.udp, s.MaxFlows),
		mode:        pick("auto", s.TCP.Mode, d.TCP.Mode),
		udpMode:     pick("auto", s.UDP.Mode, d.UDP.Mode),
		rate:        pick("", s.Stream.Rate, d.Stream.Rate),
		tunAddr:     pick("", s.Packet.Addr),
		dns:         pick("", s.Packet.DNS),
	}
	if (s.Password == nil) == (s.Env == nil) {
		return o, errors.New("specify exactly one of password and password-env")
	}
	if s.Password != nil {
		if !private {
			return o, errors.New("password requires a private file (chmod 600)")
		}
		if *s.Password == "" {
			return o, errors.New("empty password")
		}
		o.password = *s.Password
	} else {
		if !validEnv.MatchString(*s.Env) {
			return o, errors.New("invalid password-env name")
		}
		o.passwordEnv = *s.Env
		o.password = os.Getenv(*s.Env)
		if !offline && o.password == "" {
			return o, fmt.Errorf("password-env %s is unset or empty", *s.Env)
		}
	}
	o.wireOptions = wireOptions{
		transport:    pick("udp", s.Wire.Transport, d.Wire.Transport),
		mtu:          pick(1452, s.Wire.MTU, d.Wire.MTU),
		calibrate:    pick(true, s.Wire.Calibrate, d.Wire.Calibrate),
		pmtu:         pick(true, s.Wire.PMTU, d.Wire.PMTU),
		window:       pick("auto", s.Wire.Window, d.Wire.Window),
		policy:       pick("auto", s.Wire.Policy, d.Wire.Policy),
		streamWindow: pick("8MiB", s.Stream.Window, d.Stream.Window),
		connWindow:   pick("32MiB", s.Stream.Conn, d.Stream.Conn),
		sendBuffer:   pick("8MiB", s.Stream.Send, d.Stream.Send),
		tail:         pick(true, s.Stream.Tail, d.Stream.Tail),
		innerMTU:     pick(1380, s.Packet.MTU, d.Packet.MTU),
		depth:        pick(256, s.Packet.Depth, d.Packet.Depth),
		reorder:      pick(true, s.Packet.Reorder, d.Packet.Reorder),
		cc:           pick(false, s.Packet.CC, d.Packet.CC),
		fec: relay.FECConfig{
			Enabled:        pick(false, s.FEC.Enabled, d.FEC.Enabled),
			MaxGen:         pick(16, s.FEC.Gen, d.FEC.Gen),
			MinRedundancy:  pick(0, s.FEC.Min, d.FEC.Min),
			MaxRedundancy:  pick(0, s.FEC.Max, d.FEC.Max),
			ResidualTarget: pick(.001, s.FEC.Target, d.FEC.Target),
			HARQ:           pick(true, s.FEC.HARQ, d.FEC.HARQ),
		},
	}
	for _, field := range []struct {
		name, value string
		dst         *time.Duration
	}{
		{"startup-timeout", pick("20s", s.Startup, d.Startup), &o.startup},
		{"keepalive", pick("15s", s.Keepalive, d.Keepalive), &o.keepalive},
		{"report", pick("0s", s.Report, d.Report), &o.report},
		{"packet.timeout", pick("10s", s.Packet.Timeout, d.Packet.Timeout), &o.dialTimeout},
		{"packet.reorder-hold", pick("40ms", s.Packet.Hold, d.Packet.Hold), &o.hold},
		{"tcp.idle-timeout", pick("5m", s.TCP.Idle, d.TCP.Idle), &o.idle},
		{"udp.idle-timeout", pick("60s", s.UDP.Idle, d.UDP.Idle), &o.udpIdle},
	} {
		t, e := time.ParseDuration(field.value)
		if e != nil || t < 0 {
			return o, fmt.Errorf("invalid %s", field.name)
		}
		*field.dst = t
	}
	if math.IsInf(o.fec.ResidualTarget, 0) || math.IsNaN(o.fec.ResidualTarget) {
		return o, errors.New("invalid fec.target")
	}
	if endpoint(o.server) != nil {
		return o, errors.New("server must be host:port")
	}
	return o, nil
}

func (s forwardSpec) bind(g *sessionPlan) (mapping, error) {
	o := g.opts
	m := mapping{name: s.Name,
		network: pick("tcp", s.Network),
		listen:  s.Listen,
		target:  s.Target,
		mode:    pick(o.mode, s.Mode),
		idle:    o.idle,
		limit:   pick(o.max, s.MaxConns)}
	switch m.network {
	case "tcp":
		if s.MaxFlows != nil {
			return m, errors.New("max-flows is UDP only")
		}
	case "udp":
		if s.MaxConns != nil {
			return m, errors.New("max-conns is TCP only")
		}
		m.mode = pick(o.udpMode, s.Mode)
		m.idle = o.udpIdle
		m.limit = pick(o.maxFlows, s.MaxFlows)
	default:
		return m, errors.New("network must be tcp or udp")
	}
	if s.Idle != nil {
		t, err := time.ParseDuration(*s.Idle)
		if err != nil {
			return m, errors.New("invalid idle-timeout")
		}
		m.idle = t
	}
	a, err := netip.ParseAddrPort(m.listen)
	if err != nil || a.Port() == 0 || !a.Addr().IsLoopback() || a.Addr().Zone() != "" {
		return m, errors.New("listen must be a loopback IP and nonzero port")
	}
	m.listen = netip.AddrPortFrom(a.Addr().Unmap(), a.Port()).String()
	return m, nil
}

func checkInner(used map[string]string, g *sessionPlan, hub string) error {
	o := g.opts
	o.mode = "stream"
	settings, err := o.packetSettings()
	if err != nil {
		return err
	}
	for _, ip := range settings.innerHosts() {
		key := hub + "/" + ip.String()
		if other, ok := used[key]; ok && other != g.name {
			return fmt.Errorf("duplicate inner address on the same hub: %s and %s", other, g.name)
		}
		used[key] = g.name
	}
	return nil
}

func compilePlan(raw rawConfig, path string, offline, private bool) (*configPlan, error) {
	if len(raw.Sessions) == 0 || len(raw.Forwards) == 0 {
		return nil, errors.New("expected [[session]] and [[forward]]; legacy configurations are not supported")
	}
	p := &configPlan{
		tcp:         pick(128, raw.Global.TCP),
		udp:         pick(128, raw.Global.UDP),
		credentials: make(map[string]string),
	}
	if !validLimit(p.tcp) || !validLimit(p.udp) {
		return nil, errors.New("global limits must be 1..65535")
	}
	if raw.Defaults.Packet.Addr != nil || raw.Defaults.Packet.DNS != nil {
		return nil, errors.New("tun-addr and dns belong to session.packet only")
	}
	l := raw.Logging
	interval, err := time.ParseDuration(pick("0s", l.Interval))
	if err != nil {
		return nil, errors.New("invalid stats-interval")
	}
	log := logOptions{level: pick("info", l.Level),
		format:      pick("text", l.Format),
		file:        l.File,
		interval:    interval,
		connections: l.Connections}
	if err := log.validate(); err != nil {
		return nil, err
	}
	p.configPath, p.logging = path, log
	p.byName = make(map[string]*sessionPlan, len(raw.Sessions))
	used := map[string]string{}
	required := false
	for i, s := range raw.Sessions {
		if !validID.MatchString(s.Name) || p.byName[s.Name] != nil {
			return nil, fmt.Errorf("session %d: invalid or duplicate name", i+1)
		}
		o, err := s.resolve(raw.Defaults, p, private, offline)
		if err != nil {
			return nil, fmt.Errorf("session %s: %w", s.Name, err)
		}
		p.credentials[s.Name], o.password = o.password, ""
		g := &sessionPlan{name: s.Name,
			required: pick(true, s.Required),
			opts:     o}
		required = required || g.required
		host, port, _ := net.SplitHostPort(o.server)
		if ip, e := netip.ParseAddr(host); e == nil {
			host = ip.Unmap().String()
		} else {
			host = strings.TrimSuffix(strings.ToLower(host), ".")
		}
		pn, _ := strconv.Atoi(port)
		if err := checkInner(used, g, net.JoinHostPort(host, strconv.Itoa(pn))); err != nil {
			return nil, fmt.Errorf("session %s: %w", g.name, err)
		}
		p.byName[s.Name] = g
		p.groups = append(p.groups, g)
	}
	if !required {
		return nil, errors.New("at least one session must be required")
	}
	names := map[string]bool{}
	bindings := map[string]string{}
	for i, f := range raw.Forwards {
		if !validID.MatchString(f.Name) || names[f.Name] {
			return nil, fmt.Errorf("forward %d: invalid or duplicate name", i+1)
		}
		names[f.Name] = true
		g := p.byName[f.Session]
		if g == nil {
			return nil, fmt.Errorf("forward %s: missing or unknown session", f.Name)
		}
		m, err := f.bind(g)
		if err != nil {
			return nil, fmt.Errorf("forward %s: %w", f.Name, err)
		}
		k := m.network + "/" + m.listen
		if prev := bindings[k]; prev != "" {
			return nil, fmt.Errorf("duplicate listener: %s and %s", prev, m.name)
		}
		bindings[k] = m.name
		g.opts.maps = append(g.opts.maps, m)
		p.rules = append(p.rules, boundRule{g, m})
	}
	for _, g := range p.groups {
		if err := g.opts.validateAll(); err != nil {
			return nil, fmt.Errorf("session %s: %w", g.name, err)
		}
	}
	return p, nil
}
