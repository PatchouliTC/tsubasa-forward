// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"context"
	"errors"
	"net"
	"syscall"

	"github.com/AFK-in-RL/tsubasa/relay"
)

var errIdleTimeout = errors.New("forward: idle timeout")

type transferError struct {
	err    error
	upload bool // local client -> upstream
}

func (e *transferError) Error() string { return e.err.Error() }
func (e *transferError) Unwrap() error { return e.err }

// A bounded vocabulary keeps error strings and endpoints out of metric labels.
func failureReason(err error, path string) string {
	var transfer *transferError
	copying := errors.As(err, &transfer)
	var ne net.Error
	switch {
	case errors.Is(err, errIdleTimeout):
		return "idle_timeout"
	case errors.Is(err, relay.ErrNoStreams):
		return "stream_unavailable"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		if copying {
			return "io_timeout"
		}
		return "connect_timeout"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection_refused"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE), errors.Is(err, syscall.ECONNABORTED):
		// io.Copy can wrap read/write in another OpError (e.g. writeto).
		if copying {
			for e := err; e != nil; e = errors.Unwrap(e) {
				op, ok := e.(*net.OpError)
				if !ok || (op.Op != "read" && op.Op != "write") {
					continue
				}
				if (op.Op == "read") == transfer.upload {
					return "client_reset"
				}
				return "target_reset"
			}
		}
		return "socket_reset"
	}
	// The v1.310.29 relay API does not export the internal stream sentinels.
	// Only match their exact leaf messages on this path. A stream reset does
	// not identify whether dialing failed or a connected target reset.
	if path == "stream" {
		for e := err; e != nil; e = errors.Unwrap(e) {
			switch e.Error() {
			case "stream: connection closed":
				return "session_interrupted"
			case "stream: reset":
				return "stream_reset"
			}
		}
	}
	if copying {
		return "io_error"
	}
	return "open_error"
}
