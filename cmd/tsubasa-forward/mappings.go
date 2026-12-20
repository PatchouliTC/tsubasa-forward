// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
package main

import (
	"errors"
	"flag"
	"fmt"

	"net"
	"net/netip"
	"strconv"
	"strings"

	"time"

	"github.com/AFK-in-RL/tsubasa/conf"
	"github.com/AFK-in-RL/tsubasa/crypto"
)

var sections = map[string]string{
	"session":  "server password keepalive failover startup-timeout",
	"wire":     "transport mtu paths calibrate pmtu window policy obfs",
	"stream":   "max-rate tail-repair stream-window conn-window stream-send-buffer",
	"packet":   "tun-addr tun-mtu packet-dns packet-timeout reorder reorder-depth reorder-hold cc cc-compete",
	"fec":      "fec fec-gen fec-min fec-max fec-target harq",
	"defaults": "mode idle-timeout max-conns",
	"udp":      "udp-mode udp-idle-timeout max-flows",
	"logging":  "report v log-level log-format log-file log-connections stats-interval",
}

type mapping struct {
	name, listen, target, mode, network string
	idle                                time.Duration
	limit                               int
}

func applyDoc(fs *flag.FlagSet, d *conf.Doc, o *options, private bool) error {
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	seen := map[string]bool{}
	groups := map[string][]string{}
	var order []string
	for _, k := range d.Keys() {
		if d.IsArray(k) {
			return fmt.Errorf("%q must be a scalar", k)
		}
		key := k
		if section, field, ok := strings.Cut(k, "."); ok {
			if strings.HasPrefix(section, "forward-") && len(section) > 8 {
				if len(groups[section]) == 0 {
					order = append(order, section)
				}
				groups[section] = append(groups[section], field)
				continue
			}
			if !strings.Contains(" "+sections[section]+" ", " "+field+" ") {
				return fmt.Errorf("unknown group or key %q", k)
			}
			key = field
		}
		if seen[key] {
			return fmt.Errorf("duplicate setting %q", key)
		}
		seen[key] = true
		if key == "password" {
			if !private {
				return errors.New("password requires a private file (chmod 600)")
			}
			o.password = d.Str(k, "")
			continue
		}
		if fs.Lookup(key) == nil || key == "config" || key == "check" || key == "check-runtime" || key == "version" {
			return fmt.Errorf("unknown or CLI-only key %q", k)
		}
		if !explicit[key] {
			if err := fs.Set(key, d.Str(k, "")); err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
		}
	}
	if len(order) > 0 && (seen["network"] || explicit["network"] || seen["listen"] || seen["target"] || explicit["listen"] || explicit["target"]) {
		return errors.New("do not mix single network/listen/target with [forward-*]")
	}
	for _, g := range order {
		m := mapping{name: g, network: d.Str(g+".network", "tcp"), mode: o.mode, idle: o.idle, limit: o.max}
		if m.network == "udp" {
			m.mode = o.udpMode
			m.idle = o.udpIdle
			m.limit = o.maxFlows
		}
		for _, field := range groups[g] {
			k := g + "." + field
			v := d.Str(k, "")
			if m.network == "udp" && (field == "mode" || field == "idle-timeout" || field == "max-conns") || m.network != "udp" && (field == "udp-mode" || field == "udp-idle-timeout" || field == "max-flows") {
				return fmt.Errorf("%s: wrong network for this setting", k)
			}
			switch field {
			case "network":
				continue
			case "udp-mode":
				if !explicit[field] {
					m.mode = v
				}
			case "udp-idle-timeout":
				if !explicit[field] {
					t, e := time.ParseDuration(v)
					if e != nil {
						return fmt.Errorf("%s: %w", k, e)
					}
					m.idle = t
				}
			case "max-flows":
				n, e := strconv.Atoi(v)
				if e != nil {
					return fmt.Errorf("%s: %w", k, e)
				}
				m.limit = n
			case "listen":
				m.listen = v
			case "target":
				m.target = v
			case "mode":
				if !explicit["mode"] {
					m.mode = v
				}
			case "idle-timeout":
				if !explicit["idle-timeout"] {
					t, e := time.ParseDuration(v)
					if e != nil {
						return fmt.Errorf("%s: %w", k, e)
					}
					m.idle = t
				}
			case "max-conns":
				n, e := strconv.Atoi(v)
				if e != nil {
					return fmt.Errorf("%s: %w", k, e)
				}
				m.limit = n
			default:
				return fmt.Errorf("unknown mapping key %q", k)
			}
		}
		o.maps = append(o.maps, m)
	}
	return nil
}
func (o options) validateAll() error {
	if len(o.maps) == 0 {
		return errors.New("missing mapping")
	}
	if o.max < 1 || o.max > 65535 || o.idle < 0 || (o.mode != "auto" && o.mode != "stream" && o.mode != "packet") {
		return errors.New("invalid defaults")
	}
	if !validUDPMode(o.udpMode) || o.maxFlows < 1 || o.maxFlows > 65535 || o.udpIdle <= 0 {
		return errors.New("invalid UDP defaults")
	}
	seen := map[string]string{}
	for _, m := range o.maps {
		x := o
		x.listen = m.listen
		x.target = m.target
		x.mode = m.mode
		switch m.network {
		case "tcp":
		case "udp":
			if !validUDPMode(m.mode) || m.idle <= 0 || len(m.target) > 251 {
				return fmt.Errorf("%s: invalid UDP mode, expiry or target length", m.name)
			}
			if m.mode == "datagram" {
				x.mode = "stream"
			}
			h, _, _ := net.SplitHostPort(m.target)
			if ip, e := netip.ParseAddr(h); e == nil && !ip.Unmap().IsGlobalUnicast() {
				return fmt.Errorf("%s: UDP requires a unicast target", m.name)
			}
		default:
			return fmt.Errorf("%s: network must be tcp or udp", m.name)
		}
		x.max = m.limit
		x.idle = m.idle
		if err := x.validate(); err != nil {
			return fmt.Errorf("%s: %w", m.name, err)
		}
		a, _ := netip.ParseAddrPort(m.listen)
		a = netip.AddrPortFrom(a.Addr().Unmap(), a.Port())
		key := m.network + "/" + a.String()
		if prev := seen[key]; prev != "" {
			return fmt.Errorf("duplicate listener %s: %s and %s", a, prev, m.name)
		}
		seen[key] = m.name
	}
	_, err := o.relayConfig(make([]byte, crypto.PSKSize))
	return err
}
func bindAll(maps []mapping) ([]net.Listener, error) {
	var listeners []net.Listener
	for _, m := range maps {
		l, err := net.Listen("tcp", m.listen)
		if err != nil {
			for _, prev := range listeners {
				prev.Close()
			}
			return nil, fmt.Errorf("%s: %w", m.name, err)
		}
		listeners = append(listeners, l)
	}
	return listeners, nil
}
