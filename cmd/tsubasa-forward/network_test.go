// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/AFK-in-RL/tsubasa/relay"
)

// Exercise the real loopback listeners and forwarding code without requiring
// TUN, a remote server or any non-loopback traffic in CI.
type localTransport struct {
	opened chan *testFlow
}

func (l localTransport) OpenStream(addr string) (net.Conn, error) {
	return net.DialTimeout("tcp4", addr, time.Second)
}

func (l localTransport) OpenUDP(target string) (relay.DatagramFlow, error) {
	f := &testFlow{target: target, sent: make(chan string, 8), reply: make(chan string, 8), closed: make(chan struct{})}
	l.opened <- f
	return f, nil
}

type testFlow struct {
	target      string
	sent, reply chan string
	closed      chan struct{}
}

func (f *testFlow) SendDatagram(b []byte) error {
	if len(b) > 1400 {
		return relay.ErrDatagramTooLarge
	}
	f.sent <- string(b)
	return nil
}
func (f *testFlow) ReadDatagram() ([]byte, error) {
	select {
	case b := <-f.reply:
		return []byte(b), nil
	case <-f.closed:
		// Simulate an in-flight reply racing the close.
		return []byte("stale"), nil
	}
}
func (f *testFlow) Close() error                    { close(f.closed); return nil }
func (f *testFlow) SetReadDeadline(time.Time) error { return nil }

func waitForValue[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for loopback event")
		var zero T
		return zero
	}
}

func TestSamePortReloadAndIsolation(t *testing.T) {
	backend, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	transport := localTransport{opened: make(chan *testFlow, 8)}
	m := testManager(t.Context(), routes{stream: transport}, &eventLog{})
	defer m.shutdown()
	// Let the kernel select a TCP port and keep it bound while adding UDP.
	o := options{max: 4, maxFlows: 2, logOptions: logOptions{level: "error", format: "text"}, maps: []mapping{
		{name: "tcp", network: "tcp", listen: "127.0.0.1:0", target: backend.Addr().String(), mode: "stream", limit: 4},
	}}
	if err := m.apply(o); err != nil {
		t.Fatal(err)
	}
	addr := m.ports[o.maps[0].listen].Addr().String()
	o.maps = append(o.maps, mapping{name: "udp", network: "udp", listen: addr, target: "a.test:53", mode: "datagram", limit: 2, idle: time.Minute})
	if err := m.apply(o); err != nil {
		t.Fatal(err)
	}
	connect := func(network string) net.Conn {
		c, err := net.DialTimeout(network, addr, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(5 * time.Second))
		return c
	}
	tcp := connect("tcp4").(*net.TCPConn)
	backend.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
	peer, err := backend.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	peer.SetDeadline(time.Now().Add(5 * time.Second))
	a, b := connect("udp4"), connect("udp4")
	write := func(c net.Conn, s string) {
		t.Helper()
		if _, err := c.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	read := func(c net.Conn, s string) {
		t.Helper()
		var buf [64]byte
		var n int
		var e error
		if c == tcp {
			n, e = io.ReadFull(c, buf[:len(s)])
		} else {
			n, e = c.Read(buf[:])
		}
		if e != nil || string(buf[:n]) != s {
			t.Fatalf("want %q got %q: %v", s, buf[:n], e)
		}
	}
	open := func(c net.Conn, msg string) *testFlow {
		write(c, msg)
		f := waitForValue(t, transport.opened)
		if waitForValue(t, f.sent) != msg {
			t.Fatal("wrong flow")
		}
		return f
	}
	fa, fb := open(a, "one"), open(b, "two")
	fb.reply <- "second"
	fa.reply <- "first"
	read(a, "first")
	read(b, "second")
	write(a, string(make([]byte, 1500)))
	write(a, "ok")
	if waitForValue(t, fa.sent) != "ok" || m.udp.oversize.Load() != 1 {
		t.Fatal("oversize dropped the flow")
	}
	busy, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	o.maps[1].target = "b.test:53"
	bad := o
	bad.maps = append(bad.maps, mapping{name: "busy", network: "udp", listen: busy.LocalAddr().String()})
	if m.apply(bad) == nil {
		t.Fatal("conflicting bind succeeded")
	}
	write(b, "retained")
	if waitForValue(t, fb.sent) != "retained" {
		t.Fatal("rollback lost flow")
	}
	if err := m.apply(o); err != nil {
		t.Fatal(err)
	}
	waitForValue(t, fa.closed)
	waitForValue(t, fb.closed)
	fresh := open(a, "new")
	if fresh.target != "b.test:53" {
		t.Fatal(fresh.target)
	}
	fresh.reply <- "fresh"
	read(a, "fresh")

	// Changing only the session must retire the old reader too.
	other := localTransport{opened: make(chan *testFlow, 2)}
	g := testGroup("other", routes{stream: other})
	o.maps[1].group, o.maps[1].groupLimit = g, 1
	if err := m.apply(o); err != nil {
		t.Fatal(err)
	}
	waitForValue(t, fresh.closed)
	write(a, "moved")
	moved := waitForValue(t, other.opened)
	if waitForValue(t, moved.sent) != "moved" {
		t.Fatal("datagram went to the wrong session")
	}
	moved.reply <- "other"
	read(a, "other")
	m.mu.Lock()
	oldCount, newCount := m.registry.groups["test"].activeUDP, g.activeUDP
	m.mu.Unlock()
	if oldCount != 0 || newCount != 1 || m.udp.active.Load() != 1 {
		t.Fatalf("flow ownership: old=%d new=%d total=%d", oldCount, newCount, m.udp.active.Load())
	}
	if err := tcp.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if _, e := peer.Read(make([]byte, 1)); !errors.Is(e, io.EOF) {
		t.Fatalf("FIN: %v", e)
	}
	write(peer, "still connected")
	read(tcp, "still connected")
}

func TestCanceledManagerClosesUDP(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m := testManager(ctx, routes{}, &eventLog{})
	o := options{max: 1, maxFlows: 1, logOptions: logOptions{level: "error", format: "text"}, maps: []mapping{{name: "udp", network: "udp", listen: "127.0.0.1:0", mode: "datagram", limit: 1, idle: time.Second}}}
	if e := m.apply(o); e != nil {
		t.Fatal(e)
	}
	addr := m.udp.listeners["127.0.0.1:0"].socket.LocalAddr().String()
	cancel()
	m.shutdown()
	l, e := net.ListenPacket("udp4", addr)
	if e != nil {
		t.Fatal(e)
	}
	l.Close()
}
