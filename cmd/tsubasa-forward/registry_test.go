// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

// Keep socket and bridge unit tests independent of real tunnel handshakes.
func testGroup(name string, r routes) *sessionRuntime {
	g := &sessionRuntime{name: name}
	g.live.Store(&sessionClient{routes: r})
	return g
}
func testManager(ctx context.Context, r routes, l *eventLog) *manager {
	g := testGroup("test", r)
	return newManager(ctx, &sessionRegistry{groups: map[string]*sessionRuntime{g.name: g}}, l)
}
func (m *manager) apply(o options) error {
	rules := append([]mapping(nil), o.maps...)
	for i := range rules {
		if rules[i].group == nil {
			rules[i].group = m.registry.groups["test"]
			rules[i].groupLimit = 65535
		}
	}
	o.maps = rules
	p, err := m.prepare(o)
	if err != nil {
		return err
	}
	m.commit(p)
	return nil
}

func TestSessionAdmissions(t *testing.T) {
	a, b := testGroup("a", routes{}), testGroup("b", routes{})
	m := newManager(t.Context(), nil, &eventLog{})
	defer m.shutdown()
	m.max = 3
	first := mapping{group: a, groupLimit: 2, name: "first", limit: 1}
	second := mapping{group: a, groupLimit: 2, name: "second", limit: 2}
	other := mapping{group: b, groupLimit: 3, name: "third", limit: 3}
	for _, tc := range []struct {
		f      mapping
		reason string
	}{{first, ""}, {first, "limit"}, {second, ""}, {second, "limit"}, {other, ""}, {other, "limit"}} {
		if _, reason := m.admitTCP(tc.f); reason != tc.reason {
			t.Fatalf("%s: %q, want %q", tc.f.name, reason, tc.reason)
		}
	}
	b.live.Store(nil)
	if _, reason := m.admitTCP(other); reason != "session_unavailable" {
		t.Fatal(reason)
	}
	if a.activeTCP != 2 || b.activeTCP != 1 || m.counts.active != 3 {
		t.Fatal("wrong admission counters")
	}
}
func TestRegistryBindings(t *testing.T) {
	t.Setenv("LAB_JP", "jp-test")
	t.Setenv("LAB_HK", "hk-test")
	load := func(body string) *configPlan {
		t.Helper()
		p, e := loadPlan(cfgPath(t, body), false)
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	p := load(two)
	r := newRegistry(t.Context(), p, &eventLog{})
	defer r.close()
	o := r.listeners(p)
	if o.max != 32 || len(o.maps) != 2 || o.maps[0].group != r.groups["jp"] || o.maps[1].group != r.groups["hk"] || o.password != "" {
		t.Fatal("wrong group or leaked credential")
	}
	if p.replacement(load(strings.Replace(two, "jp.example", "jp2.example", 1))) == nil {
		t.Fatal("accepted hub change")
	}
	if p.replacement(load(strings.Replace(two, "15s", "18s", 1))) != nil {
		t.Fatal("mapping-only change rejected")
	}
	if p.replacement(load(two)) != nil {
		t.Fatal("same plan rejected")
	}
	t.Setenv("LAB_HK", "changed")
	if p.replacement(load(two)) == nil {
		t.Fatal("ignored changed credential")
	}
}
func TestResolvedHubConflict(t *testing.T) {
	a := &sessionPlan{name: "a", opts: options{tunAddr: "10.77.0.3/24", dialTimeout: time.Second}}
	b := &sessionPlan{name: "b", opts: options{tunAddr: "10.77.0.3/32", dialTimeout: time.Second}}
	r := newRegistry(t.Context(), &configPlan{groups: []*sessionPlan{a, b}}, &eventLog{})
	defer r.close()
	endpoint := []*net.UDPAddr{{IP: net.IPv4(127, 0, 0, 1), Port: 15300}}
	if e := r.claim(a, endpoint); e != nil {
		t.Fatal(e)
	}
	if r.claim(b, endpoint) == nil {
		t.Fatal("same address claimed twice")
	}
	r.release("a")
	if e := r.claim(b, endpoint); e != nil {
		t.Fatal(e)
	}
}
func TestOfflineGroupCannotTakeListener(t *testing.T) {
	old := &sessionPlan{name: "backup", opts: options{maps: []mapping{{name: "dns", network: "udp", listen: "127.0.0.1:1053", target: "one:53", mode: "datagram"}}}}
	p := &configPlan{groups: []*sessionPlan{old}, rules: []boundRule{{old, old.opts.maps[0]}}}
	r := newRegistry(t.Context(), p, &eventLog{})
	defer r.close()
	if err := r.validateBindings(p); err != nil {
		t.Fatal(err)
	}
	changed := *old
	changed.opts.maps = append([]mapping(nil), old.opts.maps...)
	changed.opts.maps[0].target = "two:53"
	if r.validateBindings(&configPlan{groups: []*sessionPlan{&changed}}) == nil {
		t.Fatal("offline group received a new target")
	}
}

func TestCanceledRegistry(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p := &configPlan{groups: []*sessionPlan{{name: "x", required: true}}}
	r := newRegistry(ctx, p, &eventLog{})
	if err := r.startRequired(p); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	r.close()
}
