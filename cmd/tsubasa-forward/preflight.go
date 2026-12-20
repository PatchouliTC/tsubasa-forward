// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"runtime"
	"strconv"
)

// Keep preflight and startup on the same address-family and resolution path.
// Never resolve a forwarded target with the host resolver.
func resolveServers(ctx context.Context, o options) ([]*net.UDPAddr, error) {
	host, port, err := net.SplitHostPort(o.server)
	if err != nil {
		return nil, err
	}
	pn, err := strconv.ParseUint(port, 10, 16)
	if err != nil || pn == 0 {
		return nil, errors.New("invalid server port")
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("resolve server: %w", err)
	}
	var servers []*net.UDPAddr
	for _, ip := range ips {
		ip = ip.Unmap()
		if o.transport != "udp" && !ip.Is4() {
			continue
		}
		servers = append(servers, net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, uint16(pn))))
	}
	if len(servers) == 0 {
		if o.transport != "udp" {
			return nil, errors.New("auto/faketcp require an IPv4 server")
		}
		return nil, errors.New("no server address")
	}
	return servers, nil
}

func checkRuntime(parent context.Context, o options, out io.Writer) error {
	if o.password == "" {
		return errors.New("set TSUBASA_PASSWORD or password in a private config file")
	}
	if o.transport != "udp" {
		if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
			if o.transport == "faketcp" {
				return fmt.Errorf("faketcp is not supported on %s", runtime.GOOS)
			}
			fmt.Fprintln(out, "warning: auto starts on UDP; FakeTCP is unavailable on this platform")
		} else {
			fmt.Fprintln(out, "warning: FakeTCP privileges and drivers are not tested")
		}
	}
	ctx, cancel := context.WithTimeout(parent, o.startup)
	defer cancel()
	servers, err := resolveServers(ctx, o)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "server resolved: %d usable address(es); transport=%s\n", len(servers), o.transport)
	var tcp []mapping
	for _, f := range o.maps {
		if f.network == "tcp" {
			tcp = append(tcp, f)
		}
		if f.mode == "auto" && o.tunAddr == "" {
			fmt.Fprintf(out, "warning: %s has no packet fallback address\n", f.name)
		}
	}
	ls, err := bindAll(tcp)
	if err != nil {
		return err
	}
	defer func() {
		for _, l := range ls {
			l.Close()
		}
	}()
	plan, err := new(manager).prepareUDP(o)
	if err != nil {
		return err
	}
	defer plan.rollback()
	fmt.Fprintf(out, "local binds OK: tcp=%d udp=%d packet_configured=%t\n", len(ls), len(plan), o.tunAddr != "")
	fmt.Fprintln(out, "not tested: server authentication, peer IP authorization, negotiated capabilities or target reachability")
	return nil
}
