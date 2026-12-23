// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
package main

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"github.com/AFK-in-RL/tsubasa/crypto"
)

type mapping struct {
	group                               *sessionRuntime // Set when installing a compiled plan.
	groupLimit                          int
	name, listen, target, mode, network string
	idle                                time.Duration
	limit                               int
}

func (o options) validateAll() error {
	// Standby sessions still need valid settings even without per-mapping validation.
	if o.startup <= 0 || o.paths < 1 || o.paths > crypto.MaxPaths {
		return errors.New("invalid startup timeout or path count")
	}
	if o.max < 1 || o.max > 65535 || o.idle < 0 || (o.mode != "auto" && o.mode != "stream" && o.mode != "packet") {
		return errors.New("invalid defaults")
	}
	if !validUDPMode(o.udpMode) || o.maxFlows < 1 || o.maxFlows > 65535 || o.udpIdle <= 0 {
		return errors.New("invalid UDP defaults")
	}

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
