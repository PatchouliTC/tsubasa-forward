// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

// Command tsubasa-forward maps loopback TCP and UDP ports to fixed targets over one shared client.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/AFK-in-RL/tsubasa/crypto"
	"github.com/AFK-in-RL/tsubasa/relay"
	"github.com/AFK-in-RL/tsubasa/version"
)

type options struct {
	network, udpMode string
	udpIdle          time.Duration
	maxFlows         int
	logOptions
	deprecated []string
	configPath string
	args       []string
	wireOptions
	maps                         []mapping
	mode, tunAddr, dns           string
	dialTimeout                  time.Duration
	password                     string
	check, checkRuntime, version bool
	listen, server, target, rate string
	max, paths                   int
	startup, idle                time.Duration
	verbose, obfs                bool
}

// Set at release time with -ldflags '-X main.buildVersion=vX.Y.Z'.
var buildVersion = "dev"

func buildVersions() (client, library string) {
	client, library = buildVersion, "unknown"
	if info, ok := debug.ReadBuildInfo(); ok {
		if client == "dev" && info.Main.Version != "" && info.Main.Version != "(devel)" {
			client = info.Main.Version
		}
		for _, dep := range info.Deps {
			if dep.Path == "github.com/AFK-in-RL/tsubasa" {
				library = dep.Version
				if dep.Replace != nil {
					library += " (replaced)"
				}
				break
			}
		}
	}
	return client, library
}

func printVersion() {
	client, library := buildVersions()
	fmt.Printf("tsubasa-forward %s\n", client)
	version.Version = library
	version.Print("tsubasa")
}

func main() {
	o, err := parseOptions(flag.CommandLine, os.Args[1:])
	if err != nil {
		log.Fatal(err)
	}
	if o.version {
		printVersion()
		return
	}
	if o.check || o.checkRuntime {
		for _, key := range o.deprecated {
			fmt.Fprintf(os.Stderr, "warning: %s is ignored by Tsubasa 310; remove it\n", key)
		}
	}
	if o.checkRuntime {
		if err := checkRuntime(context.Background(), o, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if o.check {
		fmt.Println("configuration OK (offline; no network or authentication attempted)")
		for _, m := range o.maps {
			fmt.Printf("%s: %s %s -> %s (%s)\n", m.name, m.network, m.listen, m.target, m.mode)
			if m.mode == "auto" && o.tunAddr == "" {
				fmt.Fprintln(os.Stderr, "warning: -tun-addr not set; Packet fallback unavailable")
			}
		}
		if o.password == "" {
			fmt.Fprintln(os.Stderr, "warning: set TSUBASA_PASSWORD before startup")
		}
		return
	}
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, o, hup); err != nil && ctx.Err() == nil {
		log.Fatalf("tsubasa-forward: %v", err)
	}
}

func endpoint(s string) error {
	h, p, err := net.SplitHostPort(s)
	n, e := strconv.ParseUint(p, 10, 16)
	if err != nil || e != nil || n == 0 || h == "" || len(s) > 255 || strings.ContainsAny(h, " \n\t\r/\x00") {
		return errors.New("expected host:port, port 1..65535, at most 255 bytes")
	}
	if strings.Contains(h, ":") {
		if _, err := netip.ParseAddr(h); err != nil {
			return err
		}
	}
	return nil
}

func (o options) validate() error {
	a, e := netip.ParseAddrPort(o.listen)
	if e != nil || !a.Addr().IsLoopback() || a.Port() == 0 {
		return errors.New("-listen must be a loopback IP and nonzero TCP port")
	}
	if err := endpoint(o.server); err != nil {
		return fmt.Errorf("-server: %w", err)
	}
	if strings.HasPrefix(o.target, "udp:") {
		return errors.New("-target: reserved udp: prefix")
	}
	if err := endpoint(o.target); err != nil {
		return fmt.Errorf("-target: %w", err)
	}
	if o.max < 1 || o.max > 65535 || o.paths < 1 || o.paths > crypto.MaxPaths || o.startup <= 0 || o.idle < 0 {
		return errors.New("invalid connection limit, path count or timeout")
	}
	_, err := o.packetSettings()
	return err
}

func run(parent context.Context, o options, hup <-chan os.Signal) error {
	if o.password == "" {
		return errors.New("set TSUBASA_PASSWORD or password in a private config file")
	}
	events := &eventLog{}
	initial, e := prepareSink(o)
	if e != nil {
		return e
	}
	events.swap(initial)
	defer events.swap(sink{})
	cfg, err := o.relayConfig(crypto.DerivePSK(o.password))
	if err != nil {
		return err
	}
	events.warnDeprecated(o)
	diag := &handshakeLog{events: events}
	cfg.Logger = log.New(diag, "", 0)
	if o.report > 0 {
		cfg.OnReport = func(s string) { events.info("link_report", "detail", s) }
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	boot, end := context.WithTimeout(ctx, o.startup)
	defer end()
	servers, err := resolveServers(boot, o)
	if err != nil {
		return err
	}
	common := o
	common.mode = "stream" // per-mapping packet target requirements were checked by validateAll
	settings, err := common.packetSettings()
	if err != nil {
		return err
	}
	cfg.Inner = settings.innerHosts()
	app := newPacketPort(ctx, settings)
	app.events = events
	defer app.Close()
	c := relay.NewPacketClient(app, servers, cfg, o.keepalive)
	ready := make(chan error, 1)
	go func() { ready <- c.Start(ctx) }()
	select {
	case <-boot.Done():
		if diag.mismatch.Load() && parent.Err() == nil {
			return fmt.Errorf("startup: incompatible wire version reported; use a Tsubasa 310 server for wire v%d or Forward v0.2.1 for 300/301: %w", crypto.Version, boot.Err())
		}
		return fmt.Errorf("startup: %w", boot.Err())
	case err := <-ready:
		if err != nil {
			return err
		}
	}
	end()
	defer func() { cancel(); c.Wait() }()
	client, library := buildVersions()
	events.info("session_established",
		"client_version", client, "tsubasa_library", library, "wire_version", crypto.Version,
		"server", o.server, "configured_transport", o.transport,
		"streams", c.StreamsAvailable(), "datagrams", c.DatagramsAvailable(),
		"packet_configured", settings.v4.IsValid(),
		"mappings", len(o.maps), "max_conns", o.max, "max_flows", o.maxFlows)
	m := newManager(ctx, routes{c, app, o.mode, o.dialTimeout}, events)
	m.link = &linkSampler{client: c}
	m.link.sample(time.Now())
	err = m.loop(o, hup, c.StreamsAvailable, c.DatagramsAvailable)
	m.stats()
	events.info("stopped")
	return err
}

type opener interface {
	OpenStream(string) (net.Conn, error)
}
