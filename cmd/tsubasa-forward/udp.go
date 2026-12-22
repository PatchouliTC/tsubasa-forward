// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AFK-in-RL/tsubasa/relay"
)

func validUDPMode(s string) bool { return s == "auto" || s == "packet" || s == "datagram" }

type datagramOpener interface {
	OpenUDP(string) (relay.DatagramFlow, error)
}
type packetUDP struct {
	net.Conn
	buf []byte
}

func (p *packetUDP) SendDatagram(b []byte) error   { _, e := p.Write(b); return e }
func (p *packetUDP) ReadDatagram() ([]byte, error) { n, e := p.Read(p.buf); return p.buf[:n], e }
func (r routes) openUDP(ctx context.Context, f mapping) (relay.DatagramFlow, string, error) {
	if f.mode != "packet" {
		op, ok := r.stream.(datagramOpener)
		if !ok {
			return nil, "datagram", errors.New("no UDP opener")
		}
		d, err := op.OpenUDP(f.target)
		if err == nil || f.mode != "auto" || !errors.Is(err, relay.ErrNoStreams) {
			return d, "datagram", err
		}
	}
	dctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	c, e := r.packet.DialContext(dctx, "udp", f.target)
	if e != nil {
		return nil, "packet", e
	}
	return &packetUDP{c, make([]byte, 65535)}, "packet", nil
}

type udpManager struct {
	listeners                                                                                       map[string]*udpPort
	max                                                                                             int64
	active, datagram, packet, fallback, sent, received, dropped, oversize, expired, failed, retired atomic.Int64
}

func (u *udpManager) snapshot() map[string]int64 {
	return map[string]int64{"active": u.active.Load(), "datagram_flows": u.datagram.Load(), "packet_flows": u.packet.Load(), "fallback": u.fallback.Load(), "sent": u.sent.Load(), "received": u.received.Load(), "dropped": u.dropped.Load(), "oversize": u.oversize.Load(), "expired": u.expired.Load(), "errors": u.failed.Load(), "retired": u.retired.Load()}
}

type udpPort struct {
	replies sync.Mutex // fence retired replies without holding the manager lock during socket I/O
	socket  *net.UDPConn
	rule    mapping
	flows   map[netip.AddrPort]*udpFlow
}
type udpFlow struct {
	q      chan []byte
	ctx    context.Context
	cancel context.CancelFunc
	change chan time.Duration
}

type udpBinding struct {
	p     *udpPort
	rule  mapping
	fresh bool
}
type udpPlan map[string]udpBinding

func (plan udpPlan) rollback() {
	for _, b := range plan {
		if b.fresh {
			b.p.socket.Close()
		}
	}
}

// Only the control loop replaces the listener map. Readers never mutate it.
func (m *manager) prepareUDP(o options) (udpPlan, error) {
	plan := udpPlan{}
	for _, rule := range o.maps {
		if rule.network != "udp" {
			continue
		}
		a, err := netip.ParseAddrPort(rule.listen)
		if err != nil {
			plan.rollback()
			return nil, err
		}
		key := netip.AddrPortFrom(a.Addr().Unmap(), a.Port()).String()
		if old := m.udp.listeners[key]; old != nil {
			plan[key] = udpBinding{old, rule, false}
			continue
		}
		s, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(a))
		if err != nil {
			plan.rollback()
			return nil, fmt.Errorf("%s: %w", rule.name, err)
		}
		plan[key] = udpBinding{&udpPort{socket: s, flows: make(map[netip.AddrPort]*udpFlow)}, rule, true}
	}
	return plan, nil
}

// Called with m.mu held. Retiring a flow immediately returns its slot. A late
// reader or cleanup cannot deliver through, or delete, its replacement.
func (m *manager) commitUDP(plan udpPlan, maxFlows int) {
	u := &m.udp
	next := make(map[string]*udpPort, len(plan))
	u.max = int64(maxFlows)
	for key, p := range u.listeners {
		b, keep := plan[key]
		if !keep || p.rule.group != b.rule.group || p.rule.target != b.rule.target || p.rule.mode != b.rule.mode || p.rule.name != b.rule.name {
			p.replies.Lock()
			for src, f := range p.flows {
				delete(p.flows, src)
				p.rule.group.activeUDP--
				u.active.Add(-1)
				if plan != nil {
					u.retired.Add(1)
				}
				f.cancel()
			}
			p.replies.Unlock()
		} else if p.rule.idle != b.rule.idle {
			for _, f := range p.flows {
				select {
				case <-f.change:
				default:
				}
				f.change <- b.rule.idle
			}
		}
		if !keep {
			p.socket.Close()
		}
	}
	for key, b := range plan {
		next[key] = b.p
		b.p.rule = b.rule
	}
	u.listeners = next
	for key, b := range plan {
		if b.fresh {
			m.wg.Add(1)
			go m.readUDP(b.p, key)
		}
	}
}

// One fixed upstream flow per local peer, scoped by listener. A slow dial or
// backpressured sender must not stall unrelated clients.
func (m *manager) readUDP(p *udpPort, key string) {
	defer m.wg.Done()
	buf := make([]byte, 65535)
	u := &m.udp
	for {
		n, src, e := p.socket.ReadFromUDPAddrPort(buf)
		if e != nil {
			m.mu.Lock()
			active := u.listeners[key] == p
			m.mu.Unlock()
			if active && m.ctx.Err() == nil {
				select {
				case m.failed <- e:
				default:
				}
			}
			return
		}
		m.mu.Lock()
		if m.ctx.Err() != nil || u.listeners[key] != p {
			m.mu.Unlock()
			return
		}
		f := p.flows[src]
		if f == nil {
			g := p.rule.group
			client := g.live.Load()
			if client == nil || g.activeUDP >= p.rule.groupLimit || len(p.flows) >= p.rule.limit || u.active.Load() >= u.max {
				g.rejectedUDP++
				u.dropped.Add(1)
				m.mu.Unlock()
				continue
			}
			ctx, cancel := context.WithCancel(m.ctx)
			f = &udpFlow{make(chan []byte, 16), ctx, cancel, make(chan time.Duration, 1)}
			p.flows[src] = f
			g.activeUDP++
			u.active.Add(1)
			m.wg.Add(1)
			go m.runUDP(p, src, f, p.rule, client.routes)
		}
		select {
		case f.q <- append([]byte(nil), buf[:n]...):
		default:
			u.dropped.Add(1)
		}
		m.mu.Unlock()
	}
}
func (m *manager) runUDP(p *udpPort, src netip.AddrPort, f *udpFlow, rule mapping, r routes) {
	defer m.wg.Done()
	u := &m.udp
	defer func() {
		m.mu.Lock()
		if p.flows[src] == f {
			delete(p.flows, src)
			rule.group.activeUDP--
			u.active.Add(-1)
		}
		u.dropped.Add(int64(len(f.q)))
		m.mu.Unlock()
	}()
	defer f.cancel()
	d, path, e := r.openUDP(f.ctx, rule)
	if e != nil {
		if f.ctx.Err() != nil {
			return
		}
		u.failed.Add(1)
		m.log.warn("udp_open_error", "session", rule.group.name, "mapping", rule.name, "error", e.Error())
		return
	}
	if path == "packet" {
		u.packet.Add(1)
		if rule.mode == "auto" {
			u.fallback.Add(1)
		}
	} else {
		u.datagram.Add(1)
	}
	m.log.info("accepted", "session", rule.group.name, "network", "udp", "mapping", rule.name, "path", path)
	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan struct{})
	defer func() { cancel(); d.Close(); <-done }()
	idle := rule.idle
	last := time.Now()
	timer := time.NewTimer(idle)
	defer timer.Stop()
	activity := make(chan struct{}, 1)
	go func() {
		defer close(done)
		for {
			b, err := d.ReadDatagram()
			if err != nil {
				if ctx.Err() == nil {
					u.failed.Add(1)
				}
				return
			}
			if ctx.Err() != nil {
				return
			}
			p.replies.Lock()
			if ctx.Err() != nil {
				p.replies.Unlock()
				return
			}
			_ = p.socket.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
			_, err = p.socket.WriteToUDPAddrPort(b, src)
			p.replies.Unlock()
			if err != nil {
				u.failed.Add(1)
				return
			}
			u.received.Add(1)
			select {
			case activity <- struct{}{}:
			default:
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-timer.C:
			u.expired.Add(1)
			return
		case idle = <-f.change:
			timer.Reset(idle - time.Since(last))
		case <-activity:
			last = time.Now()
			timer.Reset(idle)
		case b := <-f.q:
			if ctx.Err() != nil {
				u.dropped.Add(1)
				return
			}
			if e := d.SendDatagram(b); e != nil {
				u.dropped.Add(1)
				if errors.Is(e, relay.ErrDatagramTooLarge) {
					u.oversize.Add(1)
					continue
				}
				u.failed.Add(1)
				return
			}
			u.sent.Add(1)
			last = time.Now()
			timer.Reset(idle)
		}
	}
}
