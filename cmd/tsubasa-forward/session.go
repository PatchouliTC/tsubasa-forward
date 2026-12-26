// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"sync/atomic"
	"time"

	"github.com/AFK-in-RL/tsubasa/crypto"
	"github.com/AFK-in-RL/tsubasa/relay"
)

// A runtime is stable across mapping reloads and relay handshakes. Publish only
// a fully started client. The relay owns reconnection after Start succeeds.
type sessionRuntime struct {
	name     string
	required bool
	live     atomic.Pointer[sessionClient]
	// Guarded by manager.mu, including retirement of old UDP generations.
	activeTCP, activeUDP     int
	rejectedTCP, rejectedUDP uint64
}

type sessionClient struct {
	routes routes
	client *relay.Client
	port   *packetPort
	cancel context.CancelFunc
	link   linkSampler // sampled only by the control loop after publication
}

func (s *sessionClient) close() {
	s.cancel()
	// Wake the caller-owned PacketIO reader before waiting on relay workers.
	s.port.cancel()
	s.client.Wait()
	s.port.Close()
}

func (s *sessionClient) supports(o options) error {
	return supports(o, s.client.StreamsAvailable(), s.client.DatagramsAvailable())
}

func startClient(parent, boot context.Context, g *sessionPlan, key []byte, servers []*net.UDPAddr, events *eventLog) (*sessionClient, error) {
	o := g.opts
	cfg, err := o.relayConfig(key)
	if err != nil {
		return nil, err
	}
	common := o
	common.mode = "stream" // target-specific checks ran during compilation
	settings, err := common.packetSettings()
	if err != nil {
		return nil, err
	}
	cfg.Inner = settings.innerHosts()
	diag := &handshakeLog{events: events, session: g.name}
	cfg.Logger = log.New(diag, "", 0)
	if o.report > 0 {
		cfg.OnReport = func(line string) { events.info("link_report", "session", g.name, "detail", line) }
	}
	if err := boot.Err(); err != nil {
		return nil, err
	}
	// A successful client must outlive the startup deadline.
	ctx, cancel := context.WithCancel(parent)
	app := newPacketPort(ctx, settings)
	app.events = events
	app.session = g.name
	c := relay.NewPacketClient(app, servers, cfg, o.keepalive)
	live := &sessionClient{routes: routes{stream: c, packet: app, timeout: o.dialTimeout}, client: c, port: app, cancel: cancel, link: linkSampler{client: c}}
	result := make(chan error, 1)
	go func() { result <- c.Start(ctx) }()
	select {
	case err = <-result:
		if err == nil {
			err = boot.Err()
		}
	case <-boot.Done():
		cancel()
		<-result // never overlap a retiring attempt with a replacement
		err = boot.Err()
	}
	if err != nil {
		live.close()
		if diag.mismatch.Load() && errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("incompatible wire version: this client requires a compatible Tsubasa 310 or 312 hub (Wire %d); Forward v0.2.1 for 300/301 is legacy: %w", crypto.Version, err)
		}
		return nil, err
	}
	live.link.sample(time.Now())
	return live, nil
}
