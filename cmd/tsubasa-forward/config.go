// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/AFK-in-RL/tsubasa/conf"
)

func parseOptions(fs *flag.FlagSet, args []string) (options, error) {
	var o options
	o.args = append([]string(nil), args...)
	o.logOptions.flags(fs)
	o.wireOptions.flags(fs)
	// Keep reading wire-v1 files for one migration cycle. These values never
	// become session settings or cause a restart on reload.
	var failover time.Duration
	var compete bool
	fs.DurationVar(&failover, "failover", 5*time.Second, "deprecated: 310 manages failover automatically")
	fs.BoolVar(&compete, "cc-compete", false, "removed in 310; only false accepted for migration")
	var path string
	fs.Func("config", "explicit path to a grouped or flat TOML file (CLI flags override it)", func(v string) error {
		if strings.TrimSpace(v) == "" {
			return errors.New("empty path")
		}
		path = v
		return nil
	})
	fs.BoolVar(&o.check, "check", false, "validate configuration offline and exit")
	fs.BoolVar(&o.checkRuntime, "check-runtime", false, "resolve server and test local binds without connecting")
	fs.BoolVar(&o.version, "version", false, "show version")
	fs.StringVar(&o.network, "network", "tcp", "single listener: tcp or udp")
	fs.StringVar(&o.udpMode, "udp-mode", "auto", "UDP: auto, datagram or packet")
	fs.DurationVar(&o.udpIdle, "udp-idle-timeout", 60*time.Second, "UDP flow idle expiry")
	fs.IntVar(&o.maxFlows, "max-flows", 128, "maximum active UDP flows across listeners")
	fs.StringVar(&o.mode, "mode", "auto", "auto (prefer Stream), stream (strict), or packet (force tunnel TCP/IP)")
	fs.StringVar(&o.tunAddr, "tun-addr", "", "unique inner IPv4 CIDR[,IPv6 CIDR] for Packet; no host TUN created")
	fs.StringVar(&o.dns, "packet-dns", "", "tunnel IPv4 DNS resolver for Packet domain targets")
	fs.DurationVar(&o.dialTimeout, "packet-timeout", 10*time.Second, "Packet DNS and TCP dial timeout")
	fs.StringVar(&o.listen, "listen", "127.0.0.1:15302", "local loopback IP:port")
	fs.StringVar(&o.server, "server", "", "tsubasa-tun server host:port")
	fs.StringVar(&o.target, "target", "", "fixed target host:port")
	fs.StringVar(&o.rate, "max-rate", "", "stream upload limit in bit/s, e.g. 40M")
	fs.IntVar(&o.max, "max-conns", 128, "maximum active TCP connections")
	fs.IntVar(&o.paths, "paths", 1, "UDP paths per session")
	fs.DurationVar(&o.startup, "startup-timeout", 20*time.Second, "initial server resolution and handshake timeout")
	fs.DurationVar(&o.idle, "idle-timeout", 5*time.Minute, "close both directions after inactivity (0 disables)")
	fs.BoolVar(&o.obfs, "obfs", false, "match an existing server's obfs setting")
	fs.BoolVar(&o.verbose, "v", false, "relay diagnostics and per-connection byte counts")

	if err := fs.Parse(args); err != nil {
		return options{}, err
	}
	if o.check && o.checkRuntime {
		return options{}, errors.New("use either -check or -check-runtime, not both")
	}
	if o.version {
		return o, nil
	}
	if fs.NArg() != 0 {
		return options{}, errors.New("unexpected arguments; use -h")
	}
	o.configPath = path
	if path != "" {
		if err := loadConfig(fs, path, &o); err != nil {
			return options{}, fmt.Errorf("config %s: %w", path, err)
		}
	}
	if compete {
		return options{}, errors.New("cc-compete=true is no longer supported by Tsubasa 310; remove cc-compete")
	}
	if failover <= 0 {
		return options{}, errors.New("invalid legacy failover duration; remove failover for Tsubasa 310")
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "failover" || f.Name == "cc-compete" {
			o.deprecated = append(o.deprecated, f.Name)
		}
	})
	if pw := os.Getenv("TSUBASA_PASSWORD"); pw != "" {
		o.password = pw
	}
	if len(o.maps) == 0 {
		m := mapping{name: "default", network: o.network, listen: o.listen, target: o.target, mode: o.mode, idle: o.idle, limit: o.max}
		if m.network == "udp" {
			m.mode = o.udpMode
			m.idle = o.udpIdle
			m.limit = o.maxFlows
		}
		o.maps = []mapping{m}
	}
	if err := o.logOptions.validate(); err != nil {
		return options{}, err
	}
	if err := o.validateAll(); err != nil {
		return options{}, err
	}
	return o, nil
}

// Read and stat the same descriptor. Never echo a malformed line: it may contain a secret.
func loadConfig(fs *flag.FlagSet, path string, o *options) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errors.New("expected a regular file")
	}
	const maxSize = 1 << 20
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return err
	}
	if len(data) > maxSize {
		return errors.New("file exceeds 1 MiB")
	}
	doc, err := conf.Parse(data)
	if err != nil {
		line, _, _ := strings.Cut(err.Error(), ":")
		if !strings.HasPrefix(line, "line ") {
			line = "input"
		}
		return fmt.Errorf("%s: invalid syntax or duplicate key", line)
	}
	return applyDoc(fs, doc, o, runtime.GOOS == "windows" || st.Mode().Perm()&0077 == 0)
}
