// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"strings"
	"sync/atomic"
	"time"

	"github.com/AFK-in-RL/tsubasa/crypto"
	"github.com/AFK-in-RL/tsubasa/link"
	"github.com/AFK-in-RL/tsubasa/relay"
)

func (l *eventLog) warnDeprecated(o options) {
	for _, key := range o.deprecated {
		l.warn("config_deprecated", "key", key, "detail", "ignored by Tsubasa 310; remove this setting")
	}
}

// Client.Start retries VersionError internally. Surface the diagnostic even
// without verbose logs, but never let a log message control dialing or retries.
type handshakeLog struct {
	events   *eventLog
	mismatch atomic.Bool
}

func (h *handshakeLog) Write(p []byte) (int, error) {
	line := strings.TrimSpace(string(p))
	if strings.HasPrefix(line, "handshake: crypto: no protocol version in common:") && h.mismatch.CompareAndSwap(false, true) {
		h.events.failure("wire_version_mismatch", "wire_version", crypto.Version, "detail", line)
	}
	return h.events.Write(p)
}

type linkSource interface {
	Stats() relay.Stats
	Paths() []link.PathStat
}

type linkSampler struct {
	client linkSource
	last   time.Time
	up     uint64
	down   uint64
}

func pathMetrics(p link.PathStat) map[string]any {
	fields := map[string]any{
		"id": p.ID, "active": p.Active, "dead": p.Dead,
		"tx_rate_mbps": nil, "pressed": p.Pressed,
		"tx_loss_pct": nil, "rx_loss_pct": nil,
		"srtt_ms": nil, "min_rtt_ms": nil, "rtt_var_ms": nil, "queue_ms": nil,
		"unanswered_ms": p.Unanswered.Seconds() * 1000,
	}
	if p.SRTT > 0 {
		fields["srtt_ms"] = p.SRTT.Seconds() * 1000
		fields["rtt_var_ms"] = p.RTTVar.Seconds() * 1000
		fields["queue_ms"] = p.Queue.Seconds() * 1000
	}
	if p.MinRTT > 0 {
		fields["min_rtt_ms"] = p.MinRTT.Seconds() * 1000
	}
	if p.Known {
		fields["tx_loss_pct"] = p.Loss * 100
	}
	if p.InKnown {
		fields["rx_loss_pct"] = p.LossIn * 100
	}
	if p.Rate > 0 {
		fields["tx_rate_mbps"] = p.Rate * 8 / 1e6
	}
	return fields
}

// Relay byte counters span sessions. Do not mix them with closed TCP bridge
// totals or describe them as the remote sender's estimate of capacity.
func (s *linkSampler) sample(now time.Time) []any {
	st := s.client.Stats()
	var tx, rx any
	if dt := now.Sub(s.last).Seconds(); !s.last.IsZero() && dt > 0 && st.BytesUp >= s.up && st.BytesDown >= s.down {
		tx = float64(st.BytesUp-s.up) * 8 / dt / 1e6
		rx = float64(st.BytesDown-s.down) * 8 / dt / 1e6
	}
	s.last, s.up, s.down = now, st.BytesUp, st.BytesDown
	paths := make([]map[string]any, 0)
	for _, p := range s.client.Paths() {
		paths = append(paths, pathMetrics(p))
	}
	return []any{"relay_tx_mbps", tx, "relay_rx_mbps", rx, "max_wire", st.MaxWire, "secured", st.Secured, "paths", paths}
}
