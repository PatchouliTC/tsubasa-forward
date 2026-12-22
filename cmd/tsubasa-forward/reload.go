// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
package main

import (
	"context"
	"fmt"
	"maps"
	"net"
	"os"
	"reflect"
	"runtime"
	"runtime/metrics"
	"sync"
	"time"
)

type listenerState struct {
	net.Listener
	rule mapping
}
type totals struct{ active, accepted, rejected, streams, packets, fallback, failed, completed, up, down int64 }
type manager struct {
	udp      udpManager
	ctx      context.Context
	cancel   context.CancelFunc
	registry *sessionRegistry
	log      *eventLog
	mu       sync.Mutex // admissions, listener generation and counts are updated together
	ports    map[string]*listenerState
	perName  map[string]int
	max      int
	counts   totals
	reasons  map[string]int64 // TCP failures; protected by mu
	wg       sync.WaitGroup
	failed   chan error
}

func newManager(parent context.Context, r *sessionRegistry, l *eventLog) *manager {
	ctx, cancel := context.WithCancel(parent)
	return &manager{
		ctx: ctx, cancel: cancel, registry: r, log: l,
		ports: map[string]*listenerState{}, perName: map[string]int{},
		reasons: make(map[string]int64), failed: make(chan error, 1),
	}
}
func (m *manager) shutdown() {
	m.cancel()
	m.mu.Lock()
	m.commitUDP(nil, 0)
	for _, l := range m.ports {
		l.Close()
	}
	m.ports = nil
	m.mu.Unlock()
	m.wg.Wait()
}
func (m *manager) stats() {
	m.mu.Lock()
	s := m.counts
	reasons := maps.Clone(m.reasons)
	m.mu.Unlock()
	samples := []metrics.Sample{{Name: "/gc/cycles/total:gc-cycles"}, {Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(samples)
	m.log.info("stats", "udp", m.udp.snapshot(),
		"active", s.active, "accepted", s.accepted, "rejected", s.rejected,
		"stream", s.streams, "packet", s.packets, "fallback", s.fallback,
		"failed", s.failed, "failed_by_reason", reasons, "completed", s.completed, "up_bytes", s.up, "down_bytes", s.down,
		"goroutines", runtime.NumGoroutine(), "gc_cycles", samples[0].Value.Uint64(),
		"heap_objects_bytes", samples[1].Value.Uint64())
}

// The listener lock protects all three counters. The captured rule and client
// remain the owner for the lifetime of this connection, including after reload.
func (m *manager) admitTCP(f mapping) (*sessionClient, string) {
	g := f.group
	c := g.live.Load()
	reason := ""
	if c == nil {
		reason = "session_unavailable"
	} else if m.counts.active >= int64(m.max) || g.activeTCP >= f.groupLimit || m.perName[f.name] >= f.limit {
		reason = "limit"
	}
	if reason != "" {
		m.counts.rejected++
		g.rejectedTCP++
		return nil, reason
	}
	m.counts.active++
	m.counts.accepted++
	m.perName[f.name]++
	g.activeTCP++
	return c, ""
}
func (m *manager) accept(l *listenerState, key string) {
	defer m.wg.Done()
	for {
		a, err := l.Accept()
		m.mu.Lock()
		if m.ports[key] != l || m.ctx.Err() != nil {
			m.mu.Unlock()
			if a != nil {
				a.Close()
			}
			return
		}
		if err != nil {
			m.mu.Unlock()
			select {
			case m.failed <- err:
			default:
			}
			return
		}
		f := l.rule
		client, reason := m.admitTCP(f)
		if client == nil {
			m.mu.Unlock()
			a.Close()
			if reason == "limit" {
				m.log.warn(reason, "session", f.group.name, "mapping", f.name)
			}
			continue
		}
		id := m.counts.accepted
		m.wg.Add(1)
		m.mu.Unlock()
		go m.forward(f, id, a, client.routes)
	}
}
func (m *manager) forward(f mapping, id int64, a net.Conn, r routes) {
	defer m.wg.Done()
	defer a.Close()
	start := time.Now()
	r.mode = f.mode
	b, path, err := r.open(m.ctx, f.target)
	var up, down int64
	if err == nil {
		defer b.Close()
		m.mu.Lock()
		if path == "stream" {
			m.counts.streams++
		} else {
			m.counts.packets++
			if f.mode == "auto" {
				m.counts.fallback++
			}
		}
		m.mu.Unlock()
		m.log.info("accepted", "session", f.group.name, "mapping", f.name, "id", id, "path", path)
		up, down, err = bridge(m.ctx, a, b, f.idle)
	}
	var reason string
	if err != nil {
		reason = failureReason(err, path)
	}
	m.mu.Lock()
	m.counts.active--
	f.group.activeTCP--
	m.perName[f.name]--
	if m.perName[f.name] == 0 {
		delete(m.perName, f.name)
	}
	m.counts.up += up
	m.counts.down += down
	failed := err != nil && m.ctx.Err() == nil
	if failed {
		m.counts.failed++
		m.reasons[reason]++
	} else {
		m.counts.completed++
	}
	m.mu.Unlock()
	fields := []any{"session", f.group.name, "mapping", f.name, "id", id, "route", path, "up_bytes", up, "down_bytes", down, "elapsed_ms", time.Since(start).Milliseconds()}
	if failed {
		m.log.warn("connection_error", append(fields, "reason", reason, "error", err.Error())...)
	} else {
		m.log.info("closed", fields...)
	}
}
func supports(o options, streams, datagrams bool) error {
	for _, f := range o.maps {
		if f.network == "udp" {
			if !datagrams && (f.mode == "datagram" || f.mode == "auto" && o.tunAddr == "") {
				return fmt.Errorf("%s: no Datagram capability; check -streams or configure Packet", f.name)
			}
			continue
		}
		if streams {
			continue
		}
		if f.mode == "stream" || f.mode == "auto" && o.tunAddr == "" {
			return fmt.Errorf("%s: server did not negotiate Reliable Streams; enable -streams or configure auto with a unique tun-addr", f.name)
		}
	}
	return nil
}
func sessionChanged(a, b options) bool {
	return a.sessionName != b.sessionName || a.passwordEnv != b.passwordEnv || a.server != b.server || a.password != b.password || a.paths != b.paths || a.obfs != b.obfs || a.rate != b.rate || a.tunAddr != b.tunAddr || a.dns != b.dns || a.dialTimeout != b.dialTimeout || a.startup != b.startup || !reflect.DeepEqual(a.wireOptions, b.wireOptions)
}
func (m *manager) reload(old *configPlan) (*configPlan, error) {
	next, err := loadPlan(old.groups[0].opts.configPath, false)
	if err != nil {
		return old, err
	}
	if err = old.replacement(next); err != nil {
		return old, err
	}
	pending, err := m.prepare(m.registry.listeners(next))
	if err != nil {
		return old, err
	}
	defer pending.rollback()
	if err = m.install(next, pending); err != nil {
		return old, err
	}
	return next, nil
}

func (m *manager) sessionStats(now time.Time, emit bool) {
	for _, g := range m.registry.groups {
		live := g.live.Load()
		if emit {
			m.mu.Lock()
			tcp, udp, rejected, dropped := g.activeTCP, g.activeUDP, g.rejectedTCP, g.rejectedUDP
			m.mu.Unlock()
			state := "unavailable"
			if live != nil {
				state = "started"
			}
			m.log.info("session_stats", "session", g.name, "state", state, "required", g.required, "active_tcp", tcp, "active_udp", udp, "rejected_tcp", rejected, "rejected_udp", dropped)
		}
		if live != nil {
			fields := live.link.sample(now)
			if emit {
				m.log.info("link_stats", append([]any{"session", g.name}, fields...)...)
			}
		}
	}
}

func (m *manager) loop(p *configPlan, signals <-chan os.Signal) error {
	var tick *time.Ticker
	var ch <-chan time.Time
	reset := func(interval time.Duration) {
		if tick != nil {
			tick.Stop()
		}
		ch = nil
		if interval > 0 {
			tick = time.NewTicker(interval)
			ch = tick.C
		}
	}
	reset(p.groups[0].opts.interval)
	defer func() {
		if tick != nil {
			tick.Stop()
		}
	}()
	for {
		select {
		case <-m.ctx.Done():
			return nil
		case err := <-m.failed:
			return err
		case <-ch:
			m.stats()
			m.sessionStats(time.Now(), true)
		case _, ok := <-signals:
			if !ok {
				signals = nil
				continue
			}
			next, err := m.reload(p)
			if err != nil {
				m.log.failure("reload_rejected", "error", err.Error())
				continue
			}
			if interval := next.groups[0].opts.interval; interval != p.groups[0].opts.interval {
				m.sessionStats(time.Now(), false)
				reset(interval)
			}
			p = next
			m.log.info("reload_applied", "sessions", len(p.groups), "mappings", len(p.rules), "max_conns", p.tcp, "max_flows", p.udp)
		}
	}
}
