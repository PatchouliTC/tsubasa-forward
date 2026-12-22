// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
package main

import (
	"errors"
	"flag"
	"fmt"
	"math"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/AFK-in-RL/tsubasa/relay"
)

type wireOptions struct {
	transport, window, policy, streamWindow, connWindow, sendBuffer string
	mtu, innerMTU, depth                                            int
	calibrate, pmtu, tail, reorder, cc                              bool
	keepalive, hold, report                                         time.Duration
	fec                                                             relay.FECConfig
}

func (w *wireOptions) flags(fs *flag.FlagSet) {
	fs.StringVar(&w.transport, "transport", "udp", "wire: udp, faketcp or auto (UDP first)")
	fs.IntVar(&w.mtu, "mtu", 1452, "wire payload budget in bytes")
	fs.IntVar(&w.innerMTU, "tun-mtu", 1380, "Packet stack MTU (1280..1380)")
	fs.BoolVar(&w.calibrate, "calibrate", true, "calibrate the path")
	fs.BoolVar(&w.pmtu, "pmtu", true, "discover path MTU during calibration")
	fs.StringVar(&w.window, "window", "auto", "packet sizing window: auto, none or LO-HI")
	fs.StringVar(&w.policy, "policy", "auto", "packet sizing: auto, padup, split")
	fs.DurationVar(&w.keepalive, "keepalive", 15*time.Second, "session keepalive (0 off)")
	fs.DurationVar(&w.report, "report", 0, "link scorecard interval (0 off)")
	fs.BoolVar(&w.tail, "tail-repair", true, "send proactive Stream repairs")
	fs.StringVar(&w.streamWindow, "stream-window", "8MiB", "per-stream receive window")
	fs.StringVar(&w.connWindow, "conn-window", "32MiB", "shared receive window")
	fs.StringVar(&w.sendBuffer, "stream-send-buffer", "8MiB", "unsent data per stream")
	fs.BoolVar(&w.fec.Enabled, "fec", false, "Packet FEC")
	fs.IntVar(&w.fec.MaxGen, "fec-gen", 16, "Packet FEC generation size")
	fs.IntVar(&w.fec.MinRedundancy, "fec-min", 0, "minimum Packet repairs")
	fs.IntVar(&w.fec.MaxRedundancy, "fec-max", 0, "maximum Packet repairs (0 uses generation size)")
	fs.Float64Var(&w.fec.ResidualTarget, "fec-target", 0.001, "target residual loss")
	fs.BoolVar(&w.fec.HARQ, "harq", true, "allow extra repair requests with Packet FEC")
	fs.BoolVar(&w.reorder, "reorder", true, "resequence Packet traffic")
	fs.IntVar(&w.depth, "reorder-depth", 256, "Packet reorder queue limit")
	fs.DurationVar(&w.hold, "reorder-hold", 40*time.Millisecond, "Packet reorder wait")
	fs.BoolVar(&w.cc, "cc", false, "experimental Packet pacing at the shared path rate")
}

// Announce only the addresses we own, never the full interface subnet.
func (p packetSettings) innerHosts() []netip.Prefix {
	var hosts []netip.Prefix
	for _, ip := range []netip.Addr{p.v4, p.v6} {
		if ip.IsValid() {
			hosts = append(hosts, netip.PrefixFrom(ip, ip.BitLen()))
		}
	}
	return hosts
}

func capacity(key, s string) (uint64, error) {
	mul := uint64(1)
	for i, suffix := range []string{"KiB", "MiB", "GiB", "B"} {
		if strings.HasSuffix(s, suffix) {
			s = strings.TrimSuffix(s, suffix)
			if i < 3 {
				mul = 1 << uint(10*(i+1))
			}
			break
		}
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || n > (1<<30)/mul || n*mul < 65536 {
		return 0, fmt.Errorf("%s: expected 64KiB..1GiB, integer bytes, KiB, MiB or GiB", key)
	}
	return n * mul, nil
}
func (o options) relayConfig(key []byte) (relay.Config, error) {
	var c relay.Config
	w := o.wireOptions
	if w.transport != "udp" && w.transport != "auto" && w.transport != "faketcp" {
		return c, errors.New("transport must be udp, auto or faketcp")
	}
	if w.innerMTU < 1280 || w.innerMTU > 1380 || w.mtu < 1280 || w.mtu > 65507 {
		return c, errors.New("tun-mtu must be 1280..1380; mtu must be 1280..65507")
	}
	if w.keepalive < 0 || w.depth < 1 || w.depth > 65535 || w.hold <= 0 || w.fec.MaxGen <= 0 {
		return c, errors.New("invalid keepalive, reorder or fec-gen")
	}
	var err error
	if c.StreamWindow, err = capacity("stream-window", w.streamWindow); err != nil {
		return c, err
	}
	if c.ConnWindow, err = capacity("conn-window", w.connWindow); err != nil {
		return c, err
	}
	if c.StreamWindow > c.ConnWindow {
		return c, errors.New("stream-window exceeds conn-window")
	}
	n, err := capacity("stream-send-buffer", w.sendBuffer)
	if err != nil {
		return c, err
	}
	c.StreamSendBuffer = int(n)
	if c.Win, err = relay.ParseWindowIPTotal(w.window); err != nil {
		return c, err
	}
	if c.Policy, err = relay.ParsePolicy(w.policy); err != nil {
		return c, err
	}
	if c.MaxRate, err = relay.ParseRate(o.rate); err != nil || c.MaxRate < 0 || math.IsNaN(w.fec.ResidualTarget) {
		return c, errors.New("invalid max-rate or fec-target")
	}
	c.PSK = key
	c.Transport = w.transport
	c.MaxWire = w.mtu
	c.Paths = o.paths
	c.Obfs = o.obfs
	c.Calibrate = w.calibrate
	c.Calib.DiscoverMTU = w.calibrate && w.pmtu
	c.NoTailRepair = !w.tail
	c.FEC = w.fec
	c.Reorder = w.reorder
	c.ReorderDepth = w.depth
	c.ReorderHold = w.hold
	c.CC = w.cc
	c.Report = w.report
	c.Measure = w.cc || w.report > 0
	return c, c.Validate()
}
