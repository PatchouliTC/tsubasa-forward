// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

// Command tsubasa-forward maps loopback TCP and UDP ports to fixed targets over named sessions.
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
	"github.com/AFK-in-RL/tsubasa/version"
)

type options struct {
	udpMode  string
	udpIdle  time.Duration
	maxFlows int
	logOptions
	sessionName, passwordEnv string
	configPath               string

	wireOptions
	maps               []mapping
	mode, tunAddr, dns string
	dialTimeout        time.Duration
	password           string

	listen, server, target, rate string
	max, paths                   int
	startup, idle                time.Duration
	obfs                         bool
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
	c, err := parseCommand(flag.CommandLine, os.Args[1:])
	if err != nil {
		log.Fatal(err)
	}
	if c.version {
		printVersion()
		return
	}
	plan, err := loadPlan(c.path, c.check)
	if err != nil {
		log.Fatalf("config %s: %v", c.path, err)
	}
	if c.check {
		plan.print(os.Stdout)
		return
	}
	if c.checkRuntime {
		if err := checkPlan(context.Background(), plan, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, plan, hup); err != nil && ctx.Err() == nil {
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
		return errors.New("listen must be a loopback IP and nonzero port")
	}
	if err := endpoint(o.server); err != nil {
		return fmt.Errorf("server: %w", err)
	}
	if strings.HasPrefix(o.target, "udp:") {
		return errors.New("target: reserved udp: prefix")
	}
	if err := endpoint(o.target); err != nil {
		return fmt.Errorf("target: %w", err)
	}
	if o.max < 1 || o.max > 65535 || o.paths < 1 || o.paths > crypto.MaxPaths || o.startup <= 0 || o.idle < 0 {
		return errors.New("invalid connection limit, path count or timeout")
	}
	_, err := o.packetSettings()
	return err
}

type opener interface {
	OpenStream(string) (net.Conn, error)
}
