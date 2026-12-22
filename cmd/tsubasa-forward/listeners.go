// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"errors"
	"fmt"
)

// Only the control loop prepares or commits listener changes. A failed
// transaction owns only new sockets, never a socket serving the old plan.
type listenerPlan struct {
	opts  options
	ports map[string]*listenerState
	fresh []*listenerState
	udp   udpPlan
	next  *sink
}

func (p *listenerPlan) takeSink() sink {
	s := *p.next
	p.next = nil
	return s
}
func (p *listenerPlan) rollback() {
	for _, l := range p.fresh {
		l.Close()
	}
	p.fresh = nil
	p.udp.rollback()
	p.udp = nil
	if p.next != nil {
		p.next.close()
		p.next = nil
	}
}

func (m *manager) prepare(o options) (*listenerPlan, error) {
	p := &listenerPlan{opts: o, ports: map[string]*listenerState{}}
	var add []mapping
	for _, f := range o.maps {
		if f.group == nil {
			return nil, fmt.Errorf("%s: missing session binding", f.name)
		}
		if f.network == "udp" {
			continue
		}
		if old := m.ports[f.listen]; old != nil {
			p.ports[f.listen] = old
		} else {
			add = append(add, f)
		}
	}
	ls, err := bindAll(add)
	if err != nil {
		return nil, err
	}
	for i, f := range add {
		l := &listenerState{ls[i], f}
		p.ports[f.listen] = l
		p.fresh = append(p.fresh, l)
	}
	p.udp, err = m.prepareUDP(o)
	if err != nil {
		p.rollback()
		return nil, err
	}
	next, err := prepareSink(o)
	if err != nil {
		p.rollback()
		return nil, err
	}
	p.next = &next
	return p, nil
}

func (m *manager) install(plan *configPlan, p *listenerPlan) error {
	r := m.registry
	r.mu.Lock()
	if err := r.validateBindings(plan); err != nil {
		r.mu.Unlock()
		return err
	}
	if m.ctx.Err() != nil {
		r.mu.Unlock()
		return errors.New("stopping")
	}
	m.commit(p)
	r.plan = plan
	r.mu.Unlock()
	for _, f := range p.opts.maps {
		m.log.ready(f)
	}
	return nil
}

func (m *manager) commit(p *listenerPlan) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.next != nil {
		m.log.swap(p.takeSink())
	}
	m.max = p.opts.max
	m.commitUDP(p.udp, p.opts.maxFlows)
	for _, f := range p.opts.maps {
		if f.network != "udp" {
			p.ports[f.listen].rule = f
		}
	}
	for key, l := range m.ports {
		if p.ports[key] == nil {
			l.Close()
		}
	}
	m.ports = p.ports
	for _, l := range p.fresh {
		m.wg.Add(1)
		go m.accept(l, l.rule.listen)
	}
	// Ownership transferred. rollback is now harmless.
	p.fresh = nil
	p.udp = nil
}
