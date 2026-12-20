// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/AFK-in-RL/tsubasa/crypto"
	"github.com/AFK-in-RL/tsubasa/relay"
)

// A server restart destroys the remote stream connection. The same client
// must eventually serve new requests; an in-flight call need not survive.
// Use a private, in-memory echo endpoint instead of dialing a real service.
func TestStreamAfterServerRestart(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the session recovery timer")
	}
	key := make([]byte, crypto.PSKSize)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	cfg := relay.Config{PSK: key, MaxWire: 1452, Failover: time.Second}
	serverCfg := cfg
	serverCfg.Streams = true
	serverCfg.Dial = func(_ context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != "echo.test:80" {
			return nil, errors.New("unexpected destination")
		}
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			b.SetDeadline(time.Now().Add(3 * time.Second))
			var msg [4]byte
			if _, err := io.ReadFull(b, msg[:]); err == nil {
				b.Write(msg[:])
			}
		}()
		return a, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	start := func() func() {
		wire, err := net.ListenUDP("udp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		addr = wire.LocalAddr().(*net.UDPAddr)
		srv := relay.NewServer(wire, addr, serverCfg)
		sctx, stop := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- srv.Run(sctx) }()
		return func() {
			stop()
			wire.Close()
			select {
			case err := <-done:
				if err != nil && !errors.Is(err, context.Canceled) {
					t.Error(err)
				}
			case <-time.After(4 * time.Second):
				t.Error("server shutdown timed out")
			}
		}
	}
	stop := start()
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	port := newPacketPort(ctx, packetSettings{})
	client := relay.NewPacketClient(port, []*net.UDPAddr{addr}, cfg, time.Second)
	defer func() { cancel(); client.Wait(); port.Close() }()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	r := routes{stream: client, mode: "stream"}
	echo := func() error {
		c, _, err := r.open(ctx, "echo.test:80")
		if err != nil {
			return err
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(time.Second))
		if _, err := io.WriteString(c, "ping"); err != nil {
			return err
		}
		var msg [4]byte
		if _, err := io.ReadFull(c, msg[:]); err != nil {
			return err
		}
		if string(msg[:]) != "ping" {
			return errors.New("incorrect echo")
		}
		return nil
	}
	if err := echo(); err != nil {
		t.Fatal(err)
	}
	stop()
	stop = nil
	stop = start()
	for {
		err := echo()
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("no new stream after restart: %v", err)
		case <-time.After(150 * time.Millisecond):
		}
	}
	if err := echo(); err != nil {
		t.Fatal(err)
	}
}
