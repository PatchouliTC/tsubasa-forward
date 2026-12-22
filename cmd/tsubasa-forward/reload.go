// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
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
	udp     udpManager
	ctx     context.Context
	cancel  context.CancelFunc
	routes  routes
	link    *linkSampler // sampled by the control loop only
	log     *eventLog
	mu      sync.Mutex // admissions, listener generation and counts are updated together
	ports   map[string]*listenerState
	perName map[string]int
	max     int
	counts  totals
	reasons map[string]int64 // TCP failures; protected by mu
	wg      sync.WaitGroup
	failed  chan error
}

func newManager(parent context.Context, r routes, l *eventLog) *manager {
	ctx, cancel := context.WithCancel(parent)
	return &manager{
		ctx: ctx, cancel: cancel, routes: r, log: l,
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

// Called by the control loop only. No live rule changes until every bind succeeds.
func (m *manager) apply(o options) error {
	pending := map[string]*listenerState{}
	var add []mapping
	m.mu.Lock()
	for _, f := range o.maps {
		if f.network == "udp" {
			continue
		}
		if l := m.ports[f.listen]; l != nil {
			pending[f.listen] = l
		} else {
			add = append(add, f)
		}
	}
	m.mu.Unlock()
	ls, err := bindAll(add)
	if err != nil {
		return err
	}
	plan, err := m.prepareUDP(o)
	if err != nil {
		for _, l := range ls {
			l.Close()
		}
		return err
	}
	next, err := prepareSink(o)
	if err != nil {
		plan.rollback()
		for _, l := range ls {
			l.Close()
		}
		return err
	}
	for i, f := range add {
		pending[f.listen] = &listenerState{ls[i], f}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.log.swap(next)
	m.max = o.max
	m.commitUDP(plan, o.maxFlows)
	for _, f := range o.maps {
		if f.network != "udp" {
			pending[f.listen].rule = f
		}
	}
	for k, l := range m.ports {
		if pending[k] == nil {
			l.Close()
		}
	}
	m.ports = pending
	for _, f := range add {
		m.wg.Add(1)
		go m.accept(pending[f.listen], f.listen)
	}
	for _, f := range o.maps {
		m.log.ready(f)
	}
	return nil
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
		if m.counts.active >= int64(m.max) || m.perName[f.name] >= f.limit {
			m.counts.rejected++
			m.mu.Unlock()
			a.Close()
			m.log.warn("limit", "mapping", f.name)
			continue
		}
		m.counts.active++
		m.counts.accepted++
		id := m.counts.accepted
		m.perName[f.name]++
		m.wg.Add(1)
		m.mu.Unlock()
		go m.forward(f, id, a)
	}
}
func (m *manager) forward(f mapping, id int64, a net.Conn) {
	defer m.wg.Done()
	defer a.Close()
	start := time.Now()
	r := m.routes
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
		m.log.info("accepted", "mapping", f.name, "id", id, "path", path)
		up, down, err = bridge(m.ctx, a, b, f.idle)
	}
	var reason string
	if err != nil {
		reason = failureReason(err, path)
	}
	m.mu.Lock()
	m.counts.active--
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
	fields := []any{"mapping", f.name, "id", id, "route", path, "up_bytes", up, "down_bytes", down, "elapsed_ms", time.Since(start).Milliseconds()}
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
	return a.server != b.server || a.password != b.password || a.paths != b.paths || a.obfs != b.obfs || a.rate != b.rate || a.tunAddr != b.tunAddr || a.dns != b.dns || a.dialTimeout != b.dialTimeout || a.startup != b.startup || !reflect.DeepEqual(a.wireOptions, b.wireOptions)
}
func reread(o options) (options, error) {
	if o.configPath == "" {
		return options{}, errors.New("no -config supplied")
	}
	fs := flag.NewFlagSet("reload", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	n, e := parseOptions(fs, o.args)
	if e != nil {
		return options{}, e
	}
	if sessionChanged(o, n) {
		return options{}, errors.New("session, wire, report or packet settings changed; restart required")
	}
	return n, nil
}
func (m *manager) loop(o options, signals <-chan os.Signal, available, datagrams func() bool) error {
	defer m.shutdown()
	if err := supports(o, available(), datagrams()); err != nil {
		return err
	}

	if err := m.apply(o); err != nil {
		return err
	}

	var tick *time.Ticker
	var ch <-chan time.Time
	reset := func() {
		if tick != nil {
			tick.Stop()
		}
		ch = nil
		if o.interval > 0 {
			tick = time.NewTicker(o.interval)
			ch = tick.C
		}
	}
	reset()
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
			if m.link != nil {
				m.log.info("link_stats", m.link.sample(time.Now())...)
			}
		case <-signals:
			n, e := reread(o)
			if e == nil {
				e = supports(n, available(), datagrams())
			}
			if e == nil {
				e = m.apply(n)
			}
			if e != nil {
				m.log.failure("reload_rejected", "error", e.Error())
				continue
			}
			if m.link != nil && n.interval != o.interval {
				m.link.sample(time.Now())
			}
			m.log.warnDeprecated(n)
			o = n
			reset()
			m.log.info("reload_applied", "mappings", len(o.maps), "max_conns", o.max, "max_flows", o.maxFlows)
		}
	}
}
