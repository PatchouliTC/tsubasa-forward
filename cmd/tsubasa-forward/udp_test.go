// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
package main

import (
	"context"
	"errors"
	"github.com/AFK-in-RL/tsubasa/relay"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

const mixed = `[global]
max-flows=3
[[session]]
name="hub"
server="hub.example:15300"
password="test-only"
[[forward]]
name="a"
session="hub"
listen="127.0.0.1:12345"
target="10.77.0.1:53"
[[forward]]
name="b"
session="hub"
network="udp"
listen="127.0.0.1:12345"
target="10.77.0.1:53"
mode="datagram"
`

func TestUDPConfig(t *testing.T) {
	o, e := parseArgs("-config", cfgPath(t, mixed))
	if e != nil {
		t.Fatal(e)
	}
	if o.maps[1].limit != 3 || o.maps[0].network != "tcp" || o.maps[1].idle != time.Minute {
		t.Fatal(o.maps)
	}
	if supports(o, true, false) == nil || supports(o, true, true) != nil {
		t.Fatal("capabilities")
	}
	for _, x := range []string{mixed + `mode="auto"`, mixed + "max-flows=0", mixed + `idle-timeout="0s"`, strings.Replace(mixed, "network=\"udp\"", "network=\"sctp\"", 1), strings.ReplaceAll(mixed, "10.77.0.1", "239.1.1.1"), strings.ReplaceAll(mixed, "10.77.0.1", "255.255.255.255"), strings.Replace(mixed, `name="a"`, "name=\"a\"\nnetwork=\"udp\"", 1)} {
		if _, e := parseArgs("-config", cfgPath(t, x)); e == nil {
			t.Fatal(x)
		}
	}
	if _, err := parseArgs("-config", "../../examples/udp.toml", "-check"); err != nil {
		t.Fatal(err)
	}
}
func TestUDPReloadParsing(t *testing.T) {
	p := cfgPath(t, mixed)
	o, e := parseArgs("-config", p)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = reread(o); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(p, []byte(mixed+"max-flows=2\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if n, err := reread(o); err != nil || n.maps[1].limit != 2 {
		t.Fatal("UDP limit reload", err)
	}
}

type testUDP struct {
	e      error
	packet bool
}

func (f *testUDP) OpenStream(string) (net.Conn, error)        { panic("TCP called for UDP") }
func (f *testUDP) OpenUDP(string) (relay.DatagramFlow, error) { return nil, f.e }
func (f *testUDP) DialContext(_ context.Context, n, _ string) (net.Conn, error) {
	f.packet = n == "udp"
	return nil, net.ErrClosed
}
func TestUDPRoutes(t *testing.T) {
	for _, c := range []struct {
		mode   string
		e      error
		packet bool
	}{{"auto", relay.ErrNoStreams, true}, {"auto", errors.Join(relay.ErrNoStreams, errors.New("wrapped")), true}, {"auto", errors.New("unreachable"), false}, {"packet", nil, true}, {"datagram", relay.ErrNoStreams, false}} {
		f := &testUDP{e: c.e}
		r := routes{stream: f, packet: f, timeout: time.Second}
		r.openUDP(t.Context(), mapping{mode: c.mode})
		if c.packet != f.packet {
			t.Fatal(c.mode, c.e)
		}
	}
}
