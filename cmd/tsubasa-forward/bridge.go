// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
package main

import (
	"context"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Track progress in either direction, including the response after a TCP FIN.
type activeWriter struct {
	w     io.Writer
	timer *time.Timer
	idle  time.Duration
}

func (w activeWriter) Write(b []byte) (int, error) {
	n, err := w.w.Write(b)
	if n > 0 {
		w.timer.Reset(w.idle)
	}
	return n, err
}

func bridge(ctx context.Context, a, b net.Conn, idle time.Duration) (int64, int64, error) {
	var once sync.Once
	var expired atomic.Bool
	abort := func(idleTimeout bool) {
		once.Do(func() {
			expired.Store(idleTimeout)
			if r, ok := b.(interface{ Reset(byte) }); ok {
				r.Reset(1)
			}
			a.Close()
			b.Close()
		})
	}
	stop := context.AfterFunc(ctx, func() { abort(false) })
	defer stop()
	var timer *time.Timer
	if idle > 0 {
		timer = time.AfterFunc(idle, func() { abort(true) })
		defer timer.Stop()
	}
	type result struct {
		idx int
		n   int64
		err error
	}
	done := make(chan result, 2)
	pump := func(i int, dst, src net.Conn) {
		var w io.Writer = dst
		if timer != nil {
			w = activeWriter{dst, timer, idle}
		}
		n, err := io.Copy(w, src)
		if err == nil {
			if cw, ok := dst.(interface{ CloseWrite() error }); ok {
				err = cw.CloseWrite()
			} else {
				err = dst.Close()
			}
		}
		done <- result{i, n, err}
	}
	go pump(0, b, a)
	go pump(1, a, b)
	var counts [2]int64
	var first error
	for range 2 {
		r := <-done
		counts[r.idx] = r.n
		if r.err != nil && first == nil {
			abort(false)
			first = &transferError{err: r.err, upload: r.idx == 0}
		}
	}
	if expired.Load() {
		first = errIdleTimeout
	}
	return counts[0], counts[1], first
}
