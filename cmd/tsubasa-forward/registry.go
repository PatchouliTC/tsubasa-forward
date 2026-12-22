// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"github.com/AFK-in-RL/tsubasa/crypto"
)

// Membership never changes. Each supervisor publishes at most one client.
// A reconnect on that client is not a new group or a new admission budget.
type sessionRegistry struct {
	ctx    context.Context
	cancel context.CancelFunc
	log    *eventLog
	groups map[string]*sessionRuntime
	slots  chan struct{}
	derive chan struct{}
	wg     sync.WaitGroup
	mu     sync.Mutex // serializes address claims and publication against plan changes
	claims map[string]string
	plan   *configPlan
}

func newRegistry(parent context.Context, p *configPlan, l *eventLog) *sessionRegistry {
	ctx, cancel := context.WithCancel(parent)
	r := &sessionRegistry{ctx: ctx, cancel: cancel, log: l, plan: p, groups: make(map[string]*sessionRuntime), slots: make(chan struct{}, 2), derive: make(chan struct{}, 1), claims: make(map[string]string)}
	for _, g := range p.groups {
		r.groups[g.name] = &sessionRuntime{name: g.name, required: g.required}
	}
	return r
}

func (r *sessionRegistry) close() {
	r.cancel()
	r.wg.Wait()
	for _, g := range r.groups {
		if c := g.live.Swap(nil); c != nil {
			c.close()
		}
	}
}

func (r *sessionRegistry) claim(g *sessionPlan, servers []*net.UDPAddr) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	candidate := make(map[string]string)
	for _, a := range servers {
		if err := checkInner(candidate, g, a.String()); err != nil {
			return err
		}
	}
	for k := range candidate {
		if other := r.claims[k]; other != "" && other != g.name {
			return fmt.Errorf("inner address already claimed by session %s", other)
		}
	}
	for k := range candidate {
		r.claims[k] = g.name
	}
	return nil
}
func (r *sessionRegistry) release(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range r.claims {
		if v == name {
			delete(r.claims, k)
		}
	}
}

func (r *sessionRegistry) attempt(g *sessionPlan, password string, key *[]byte) error {
	select {
	case r.slots <- struct{}{}:
	case <-r.ctx.Done():
		return r.ctx.Err()
	}
	defer func() { <-r.slots }()
	if r.ctx.Err() != nil {
		return r.ctx.Err()
	}
	if *key == nil {
		// Queueing for the derivation slot does not consume the group's timeout.
		select {
		case r.derive <- struct{}{}:
		case <-r.ctx.Done():
			return r.ctx.Err()
		}
		if r.ctx.Err() == nil {
			*key = crypto.DerivePSK(password)
		}
		<-r.derive
		if err := r.ctx.Err(); err != nil {
			return err
		}
	}
	boot, end := context.WithTimeout(r.ctx, g.opts.startup)
	defer end()
	servers, err := resolveServers(boot, g.opts)
	if err != nil {
		return err
	}
	if err = r.claim(g, servers); err != nil {
		return err
	}
	live, err := startClient(r.ctx, boot, g, *key, servers, r.log)
	if err != nil {
		r.release(g.name)
		return err
	}
	// An optional session may have completed while a mapping reload committed.
	r.mu.Lock()
	current := r.plan.byName(g.name)
	err = live.supports(current.opts)
	if err == nil {
		err = r.ctx.Err()
	}
	if err == nil {
		r.groups[g.name].live.Store(live)
	}
	r.mu.Unlock()
	if err != nil {
		live.close()
		r.release(g.name)
		return err
	}
	client, library := buildVersions()
	r.log.info("session_established", "session", g.name, "required", g.required, "client_version", client, "tsubasa_library", library, "wire_version", crypto.Version, "server", g.opts.server, "configured_transport", g.opts.transport, "streams", live.client.StreamsAvailable(), "datagrams", live.client.DatagramsAvailable(), "packet_configured", g.opts.tunAddr != "", "mappings", len(current.opts.maps), "max_conns", current.opts.max, "max_flows", current.opts.maxFlows)
	return nil
}

func (r *sessionRegistry) startRequired(p *configPlan) error {
	results := make(chan error, len(p.groups))
	n := 0
	for _, g := range p.groups {
		if !g.required {
			continue
		}
		n++
		r.wg.Go(func() {
			var key []byte
			err := r.attempt(g, p.credentials[g.name], &key)
			if err != nil {
				err = fmt.Errorf("session %s: %w", g.name, err)
			}
			results <- err
		})
	}
	for range n {
		select {
		case <-r.ctx.Done():
			return r.ctx.Err()
		case err := <-results:
			if err != nil {
				r.cancel()
				return err
			}
		}
	}
	return nil
}
func (r *sessionRegistry) startOptional(p *configPlan) {
	for _, g := range p.groups {
		if g.required {
			continue
		}
		r.wg.Go(func() {
			var key []byte
			for delay := time.Second; r.ctx.Err() == nil; delay = min(30*time.Second, 2*delay) {
				if err := r.attempt(g, p.credentials[g.name], &key); err == nil || r.ctx.Err() != nil {
					return
				} else {
					r.log.warn("session_unavailable", "session", g.name, "retry_in", delay.String(), "error", err.Error())
				}
				select {
				case <-r.ctx.Done():
					return
				case <-time.After(delay):
				}
			}
		})
	}
}

func (p *configPlan) byName(name string) *sessionPlan {
	for _, g := range p.groups {
		if g.name == name {
			return g
		}
	}
	return nil
}

// Bind immutable listener rules to stable slots. Do not copy credentials or
// transport settings into per-connection state.
func (r *sessionRegistry) listeners(p *configPlan) options {
	first := p.groups[0].opts
	o := options{logOptions: first.logOptions, configPath: first.configPath, max: p.tcp, maxFlows: p.udp}
	for _, b := range p.rules {
		f := b.rule
		f.group = r.groups[b.group.name]
		f.groupLimit = b.group.opts.max
		if f.network == "udp" {
			f.groupLimit = b.group.opts.maxFlows
		}
		o.maps = append(o.maps, f)
	}
	return o
}

func (p *configPlan) replacement(next *configPlan) error {
	if len(p.groups) != len(next.groups) {
		return errors.New("session membership changed; restart required")
	}
	for _, g := range p.groups {
		h := next.byName(g.name)
		if h == nil || g.required != h.required || p.credentials[g.name] != next.credentials[g.name] || sessionChanged(g.opts, h.opts) {
			return fmt.Errorf("session %s changed; restart required", g.name)
		}
	}
	return nil
}

// Called with r.mu held. Offline optional groups may retain existing bindings
// but cannot silently take ownership of another group's listener.
func (r *sessionRegistry) validateBindings(p *configPlan) error {
	old := make(map[string]boundRule, len(r.plan.rules))
	for _, b := range r.plan.rules {
		old[b.rule.name] = b
	}
	for _, g := range p.groups {
		if c := r.groups[g.name].live.Load(); c != nil {
			if err := c.supports(g.opts); err != nil {
				return fmt.Errorf("session %s: %w", g.name, err)
			}
			continue
		}
		if g.required {
			return fmt.Errorf("session %s not ready", g.name)
		}
		for _, f := range g.opts.maps {
			prev, ok := old[f.name]
			if !ok || prev.group.name != g.name || prev.rule.target != f.target || prev.rule.network != f.network || prev.rule.listen != f.listen || prev.rule.mode != f.mode {
				return fmt.Errorf("cannot rebind %s to offline session %s", f.name, g.name)
			}
		}
	}
	return nil
}

func run(parent context.Context, plan *configPlan, hup <-chan os.Signal) error {
	events := &eventLog{}
	r := newRegistry(parent, plan, events)
	defer events.swap(sink{})
	m := newManager(r.ctx, r, events)
	defer func() {
		r.cancel()
		m.shutdown()
		r.close()
		m.stats()
		events.info("stopped")
	}()
	// Reserve all sockets before spending time on the first handshake. Publish
	// nothing to the forwarding workers until all mandatory groups are ready.
	initial := r.listeners(plan)
	pending, err := m.prepare(initial)
	if err != nil {
		return err
	}
	defer pending.rollback()
	events.swap(pending.takeSink())
	if err = r.startRequired(plan); err != nil {
		return err
	}
	if err = m.install(plan, pending); err != nil {
		return err
	}
	r.startOptional(plan)
	events.info("application_ready", "sessions", len(plan.groups), "mappings", len(plan.rules))
	return m.loop(plan, hup)
}
