// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"syscall"
	"testing"
	"time"

	"github.com/AFK-in-RL/tsubasa/relay"
)

func TestFailureReasons(t *testing.T) {
	reset := func(op string, upload bool) error {
		inner := &net.OpError{Op: op, Err: syscall.ECONNRESET}
		return &transferError{&net.OpError{Op: "writeto", Err: inner}, upload}
	}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{reset("read", true), "client_reset"}, {reset("write", false), "client_reset"},
		{reset("read", false), "target_reset"}, {reset("write", true), "target_reset"},
		{syscall.EPIPE, "socket_reset"}, {syscall.ECONNREFUSED, "connection_refused"},
		{context.DeadlineExceeded, "connect_timeout"},
		{&transferError{context.DeadlineExceeded, false}, "io_timeout"},
		{fmt.Errorf("open: %w", relay.ErrNoStreams), "stream_unavailable"},
		{fmt.Errorf("read: %w", errors.New("stream: connection closed")), "session_interrupted"},
		{errors.New("stream: reset"), "stream_reset"},
		{errors.New("other"), "open_error"},
		{&transferError{errors.New("other"), true}, "io_error"},
	} {
		if got := failureReason(tc.err, "stream"); got != tc.want {
			t.Errorf("%v: got %s want %s", tc.err, got, tc.want)
		}
	}
	if failureReason(errors.New("stream: reset"), "packet") != "open_error" {
		t.Fatal("matched stream text on packet path")
	}
}

func TestBridgeIdleReason(t *testing.T) {
	a, b := net.Pipe()
	c, d := net.Pipe()
	defer b.Close()
	defer d.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, _, err := bridge(ctx, a, c, 20*time.Millisecond)
	if !errors.Is(err, errIdleTimeout) || failureReason(err, "stream") != "idle_timeout" {
		t.Fatalf("idle abort: %v", err)
	}
}

type unavailableStream struct{}

func (unavailableStream) OpenStream(string) (net.Conn, error) { return nil, relay.ErrNoStreams }

func TestFailureAccounting(t *testing.T) {
	var buf bytes.Buffer
	log := &eventLog{current: sink{logger: slog.New(slog.NewJSONHandler(&buf, nil))}}
	m := testManager(t.Context(), routes{stream: unavailableStream{}}, log)
	defer m.shutdown()
	f := mapping{name: "test", mode: "stream", group: m.registry.groups["test"]}
	for i := 1; i <= 2; i++ {
		a, b := net.Pipe()
		m.counts.active++
		f.group.activeTCP++
		m.perName[f.name]++
		m.wg.Add(1)
		m.forward(f, int64(i), a, f.group.live.Load().routes)
		b.Close()
	}
	m.stats()
	dec := json.NewDecoder(&buf)
	for range 2 {
		var entry struct{ Msg, Reason string }
		if err := dec.Decode(&entry); err != nil || entry.Msg != "connection_error" || entry.Reason != "stream_unavailable" {
			t.Fatalf("event: %+v %v", entry, err)
		}
	}
	var stats struct {
		Failed  int
		Reasons map[string]int `json:"failed_by_reason"`
	}
	if err := dec.Decode(&stats); err != nil || stats.Failed != 2 || stats.Reasons["stream_unavailable"] != 2 {
		t.Fatalf("stats: %+v %v", stats, err)
	}
}
