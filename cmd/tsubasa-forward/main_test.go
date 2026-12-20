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

func TestOptions(t *testing.T) {
	o := options{mode: "auto", dialTimeout: time.Second, listen: "127.0.0.1:8080", server: "server.test:15300", target: "[fd09::2]:22", paths: 1, max: 10, startup: time.Second}
	if err := o.validate(); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"0.0.0.0:8080", "[::]:8888", "127.0.0.1:0", ":22"} {
		o.listen = s
		if o.validate() == nil {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"host", "user:0", "host:65536", "bad host:1", "[udp:bad]:3"} {
		if endpoint(s) == nil {
			t.Fatal(s)
		}
	}
}

func TestPacketPumpCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := newPacketPort(ctx, packetSettings{})
	defer p.Close()
	cancel()
	_, err := p.ReadPacket()
	if !errors.Is(err, relay.ErrNoPacket) {
		t.Fatal(err)
	}
}

func tcpPair(t *testing.T) (*net.TCPConn, *net.TCPConn) {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	a, err := net.DialTCP("tcp4", nil, ln.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	b, err := ln.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*net.TCPConn{a, b} {
		c.SetDeadline(time.Now().Add(3 * time.Second))
		t.Cleanup(func() { c.Close() })
	}
	return a, b
}

func TestHalfClose(t *testing.T) {
	a, x := tcpPair(t)
	b, y := tcpPair(t)
	done := make(chan error, 1)
	go func() { _, _, e := bridge(t.Context(), x, y, time.Second); done <- e }()
	for _, p := range [][2]*net.TCPConn{{a, b}, {b, a}} {
		if _, e := p[0].Write([]byte("hello")); e != nil {
			t.Fatal(e)
		}
		p[0].CloseWrite()
		v, e := io.ReadAll(p[1])
		if e != nil || string(v) != "hello" {
			t.Fatal(string(v), e)
		}
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}

func TestIdleAndCancel(t *testing.T) {
	for _, d := range []time.Duration{0, 30 * time.Millisecond} {
		ctx, cancel := context.WithCancel(t.Context())
		a, b := net.Pipe()
		defer b.Close()
		x, y := net.Pipe()
		defer y.Close()
		done := make(chan struct{})
		go func() { bridge(ctx, a, x, d); close(done) }()
		if d == 0 {
			cancel()
		}
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("stuck bridge")
		}
		cancel()
	}
}

type stubOpener struct{ opened chan net.Conn }

func (s stubOpener) OpenStream(string) (net.Conn, error) {
	a, b := net.Pipe()
	s.opened <- b
	return a, nil
}
func TestLimitAndActiveShutdown(t *testing.T) { checkLimit(t, 1, 2, 0) }
