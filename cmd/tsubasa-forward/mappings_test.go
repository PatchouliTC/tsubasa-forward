// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
package main

import (
	"errors"
	"github.com/AFK-in-RL/tsubasa/crypto"
	"io"
	"net"
	"testing"
	"time"
)

const multi = `[global]
max-conns=17
[defaults.tcp]
mode="stream"
idle-timeout="9s"
[[session]]
name="main"
server="hub.example:15300"
password="test-only"
[session.packet]
tun-addr="10.77.0.4/24"
[[forward]]
name="one"
session="main"
listen="127.0.0.1:32101"
target="10.77.0.1:80"
[[forward]]
name="two"
session="main"
listen="127.0.0.1:32102"
target="10.77.0.2:22"
mode="packet"
max-conns=3
`

func TestGroups(t *testing.T) {
	p := cfgPath(t, multi)
	o, err := parseArgs("-config", p)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.maps) != 2 || o.maps[0].mode != "stream" || o.maps[1].mode != "packet" || o.maps[1].limit != 3 || o.maps[0].idle != 9*time.Second {
		t.Fatal(o.maps)
	}
	if _, err = parseArgs("-config", p, "-target", "x:80"); err == nil {
		t.Fatal("ambiguous target")
	}
	if _, err = parseArgs("-config", "../../examples/multi.toml", "-check"); err != nil {
		t.Fatal(err)
	}
}
func TestGroupErrors(t *testing.T) {
	for _, bad := range []string{`[defaults.wire]
transport="auto"
paths=17`, `[defaults.wire]
transport="faketcp"
paths=0`, `[defaults.stream]
window="64MiB"`, `[defaults.stream]
conn-window="4MB"`, `[defaults.stream]
send-buffer="18446744073709551615GiB"`, `[defaults.fec]
min=18`, `[defaults.wire]
server="x:1"`, `[defaults.packet]
cc-compete=true`, `[[forward]]
name="x"
session="main"
listen="127.0.0.1:32101"
target="x:1"`, `[[forward]]
name="x"
session="main"
target="x:1"`} {
		if _, err := parseArgs("-config", cfgPath(t, multi+bad)); err == nil {
			t.Error(bad)
		}
	}
}
func TestMultipathTransportConfig(t *testing.T) {
	for _, transport := range []string{"udp", "auto", "faketcp"} {
		body := multi + "[defaults.wire]\ntransport=\"" + transport + "\"\npaths=2\n"
		o, err := parseArgs("-config", cfgPath(t, body))
		if err != nil {
			t.Fatal(transport, err)
		}
		cfg, err := o.relayConfig(make([]byte, crypto.PSKSize))
		if err != nil || cfg.Paths != 2 || cfg.Transport != transport {
			t.Fatalf("%s: transport=%s paths=%d err=%v", transport, cfg.Transport, cfg.Paths, err)
		}
	}
}

func TestWireConfig(t *testing.T) {
	o, e := parseArgs("-config", cfgPath(t, multi+`[defaults.wire]
transport="auto"
[defaults.stream]
window="2MiB"
send-buffer="512KiB"
tail-repair=false
[defaults.fec]
enabled=true
gen=8
`))
	if e != nil {
		t.Fatal(e)
	}
	c, e := o.relayConfig(make([]byte, crypto.PSKSize))
	if e != nil || c.Transport != "auto" || !c.FEC.Enabled || c.FEC.MaxGen != 8 || !c.NoTailRepair || c.StreamWindow != 2<<20 || c.StreamSendBuffer != 512<<10 {
		t.Fatal(e)
	}
}
func TestRollback(t *testing.T) {
	l, _ := net.Listen("tcp4", "127.0.0.1:0")
	defer l.Close()
	a, _ := net.Listen("tcp4", "127.0.0.1:0")
	free := a.Addr().String()
	a.Close()
	if _, e := bindAll([]mapping{{listen: free}, {listen: l.Addr().String()}}); e == nil {
		t.Fatal("busy listener")
	}
	b, e := net.Listen("tcp4", free)
	if e != nil {
		t.Fatal(e)
	}
	b.Close()
}
func TestSharedLimit(t *testing.T) { checkLimit(t, 2, 1, 1) }
func checkLimit(t *testing.T, limit, total, idx int) {
	maps := []mapping{{name: "x", listen: "127.0.0.1:0", mode: "stream", limit: limit}, {name: "y", listen: "127.0.0.2:0", mode: "stream", limit: limit}}
	s := stubOpener{make(chan net.Conn, 2)}
	log := &eventLog{}
	m := testManager(t.Context(), routes{stream: s}, log)
	if err := m.apply(options{maps: maps, max: total, logOptions: logOptions{level: "error", format: "text"}}); err != nil {
		t.Fatal(err)
	}
	dial := func(i int) net.Conn {
		c, e := net.DialTimeout("tcp", m.ports[maps[i].listen].Addr().String(), time.Second)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	dial(0)
	select {
	case r := <-s.opened:
		defer r.Close()
	case <-time.After(time.Second):
		t.Fatal("no open")
	}
	c := dial(idx)
	c.SetReadDeadline(time.Now().Add(time.Second))
	if _, e := c.Read(make([]byte, 1)); !errors.Is(e, io.EOF) {
		t.Fatal(e)
	}
	done := make(chan struct{})
	go func() { m.shutdown(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("active shutdown stuck")
	}
	if len(s.opened) != 0 {
		t.Fatal("limit exceeded")
	}
}
