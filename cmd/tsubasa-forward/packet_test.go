// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
package main

import (
	"context"
	"errors"
	"github.com/AFK-in-RL/tsubasa/relay"
	"net"
	"testing"
	"time"
)

type fakeRoute struct {
	err              error
	streams, packets int
}

func (f *fakeRoute) OpenStream(string) (net.Conn, error) { f.streams++; return nil, f.err }
func (f *fakeRoute) DialContext(context.Context, string, string) (net.Conn, error) {
	f.packets++
	return nil, nil
}
func TestSelection(t *testing.T) {
	reset := errors.New("reset")
	for _, tc := range []struct {
		mode         string
		cause        error
		wantS, wantP int
		wantErr      error
	}{
		{"auto", nil, 1, 0, nil}, {"auto", relay.ErrNoStreams, 1, 1, nil}, {"auto", errors.Join(relay.ErrNoStreams, errors.New("wrapped")), 1, 1, nil}, {"auto", reset, 1, 0, reset}, {"packet", nil, 0, 1, nil}, {"stream", relay.ErrNoStreams, 1, 0, relay.ErrNoStreams}} {
		f := &fakeRoute{err: tc.cause}
		r := routes{f, f, tc.mode, time.Second}
		_, _, err := r.open(t.Context(), "x:1")
		if !errors.Is(err, tc.wantErr) || f.streams != tc.wantS || f.packets != tc.wantP {
			t.Errorf("%+v: %v %+v", tc, err, f)
		}
	}
}
func TestPacketOptions(t *testing.T) {
	for _, tc := range []struct {
		mode, inner, dns, target string
		ok                       bool
	}{
		{"auto", "", "", "x:1", true}, {"packet", "", "", "x:1", false}, {"auto", "10.77.0.3/24", "", "x:1", false}, {"auto", "10.77.0.3/24", "10.77.0.1", "x:1", true}, {"packet", "127.0.0.1/8", "", "10.0.0.1:1", false}, {"auto", "10.77.0.3/24", "", "[fd09::2]:22", false}, {"auto", "10.77.0.3/24,fd09::3/64", "", "[fd09::2]:22", true}, {"direct", "", "", "x:1", false}} {
		_, err := parseArgs("-server", "hub.test:15300", "-mode", tc.mode, "-tun-addr", tc.inner, "-packet-dns", tc.dns, "-target", tc.target)
		if (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
