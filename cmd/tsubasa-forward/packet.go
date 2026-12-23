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

	"github.com/AFK-in-RL/tsubasa/netcfg"
	"github.com/AFK-in-RL/tsubasa/relay"
)

type packetSettings struct {
	v4, v6, dns netip.Addr
	mtu         uint32
}

func (o options) packetSettings() (p packetSettings, err error) {
	p.mtu = uint32(o.innerMTU)
	if o.mode != "auto" && o.mode != "stream" && o.mode != "packet" {
		return p, errors.New("TCP mode must be auto, stream, or packet")
	}
	if o.dialTimeout <= 0 {
		return p, errors.New("session.packet.timeout must be positive")
	}
	if o.dns != "" {
		p.dns, err = netip.ParseAddr(o.dns)
		if err != nil || !p.dns.Is4() || !p.dns.IsGlobalUnicast() {
			return p, errors.New("session.packet.dns must be a unicast IPv4 address")
		}
	}
	if o.tunAddr == "" {
		if o.mode == "packet" || o.dns != "" {
			return p, errors.New("Packet requires a unique session.packet.tun-addr")
		}
		return p, nil
	}
	a, b, err := netcfg.TunAddrs(o.tunAddr)
	if err != nil {
		return p, err
	}
	p.v4, p.v6 = a.Addr(), b.Addr()
	if !p.v4.Is4() || !p.v4.IsGlobalUnicast() || p.v6.IsValid() && (!p.v6.IsGlobalUnicast() || p.v6.Is4In6()) {
		return p, errors.New("session.packet.tun-addr needs usable IPv4 CIDR and optional IPv6 CIDR")
	}
	if o.mode == "stream" {
		return p, nil
	}
	host, _, _ := net.SplitHostPort(o.target)
	ip, e := netip.ParseAddr(host)
	if e != nil && !p.dns.IsValid() {
		return p, errors.New("domain target in Packet mode requires session.packet.dns (IPv4, A records)")
	}
	if e == nil && ip.Unmap().Is6() && !p.v6.IsValid() {
		return p, errors.New("IPv6 Packet target requires IPv6 in session.packet.tun-addr")
	}
	return p, nil
}

type packetDialer interface {
	DialContext(context.Context, string, string) (net.Conn, error)
}
type routes struct {
	stream  opener
	packet  packetDialer
	mode    string
	timeout time.Duration
}

// Select once per accepted TCP connection. Never replay a write or retry a reset.
func (r routes) open(ctx context.Context, target string) (net.Conn, string, error) {
	if r.mode != "packet" {
		c, err := r.stream.OpenStream(target)
		if err == nil || r.mode != "auto" || !errors.Is(err, relay.ErrNoStreams) {
			return c, "stream", err
		}
	}
	dctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	c, err := r.packet.DialContext(dctx, "tcp", target)
	return c, "packet", err
}

// One dormant PacketIO per relay.Client. The first fallback starts gVisor;
// established packet flows keep running when new connections use streams again.
type packetPort struct {
	session string
	events  *eventLog
	ctx     context.Context
	cancel  context.CancelFunc
	cfg     packetSettings
	q       chan []byte
	once    sync.Once
	ns      atomic.Pointer[Originator]
	err     error
	wg      sync.WaitGroup
}

func newPacketPort(parent context.Context, cfg packetSettings) *packetPort {
	ctx, cancel := context.WithCancel(parent)
	return &packetPort{ctx: ctx, cancel: cancel, cfg: cfg, q: make(chan []byte, 512)}
}
func (p *packetPort) ReadPacket() ([]byte, error) {
	select {
	case <-p.ctx.Done():
		return nil, relay.ErrNoPacket
	case b := <-p.q:
		return b, nil
	}
}
func (p *packetPort) WritePacket(b []byte) error {
	if n := p.ns.Load(); n != nil {
		n.Inject(b)
	}
	return nil
}
func (p *packetPort) Close() error {
	p.cancel()
	p.wg.Wait()
	if n := p.ns.Swap(nil); n != nil {
		n.Close()
	}
	return nil
}
func (p *packetPort) start() {
	if !p.cfg.v4.IsValid() {
		p.err = errors.New("Stream unavailable; configure a unique session.packet.tun-addr for Packet fallback")
		return
	}
	n, err := NewOriginator(p.cfg.mtu, p.cfg.v4, p.cfg.dns, func(b []byte) error {
		select {
		case p.q <- append([]byte(nil), b...):
		case <-p.ctx.Done():
			return p.ctx.Err()
		}
		return nil
	})
	if err != nil {
		p.err = err
		return
	}
	if p.cfg.v6.IsValid() {
		if err := n.AddAddress(p.cfg.v6); err != nil {
			n.Close()
			p.err = err
			return
		}
	}
	p.ns.Store(n)
	p.wg.Add(1)
	go func() { defer p.wg.Done(); n.Run(p.ctx) }()
	if p.events != nil {
		p.events.info("Packet stack active", "session", p.session, "family", "ip")
	}
}
func (p *packetPort) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	p.once.Do(p.start)
	if p.err != nil {
		return nil, p.err
	}
	n := p.ns.Load()
	if n == nil {
		return nil, net.ErrClosed
	}
	c, err := n.DialContext(ctx, network, addr)
	if err != nil {
		return nil, fmt.Errorf("tunnel %s: %w", network, err)
	}
	return c, nil
}
