// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AFK-in-RL/tsubasa/crypto"
	"github.com/AFK-in-RL/tsubasa/link"
	"github.com/AFK-in-RL/tsubasa/relay"
)

func TestWire2Migration(t *testing.T) {
	o, err := parseArgs("-config", cfgPath(t, base+"[session]\nfailover=5s\n[packet]\ncc-compete=false\n"))
	if err != nil || !slices.Equal(o.deprecated, []string{"cc-compete", "failover"}) {
		t.Fatalf("%v, %v", o.deprecated, err)
	}
	clean, err := parseArgs("-config", cfgPath(t, base))
	if err != nil || sessionChanged(o, clean) || len(clean.deprecated) != 0 {
		t.Fatal("obsolete options should not affect the session", err)
	}
	if _, err := parseArgs("-config", cfgPath(t, base), "-cc", "-cc-compete"); err == nil || !strings.Contains(err.Error(), "cc-compete") {
		t.Fatal("expected migration guidance", err)
	}
}

func TestHostAnnouncements(t *testing.T) {
	o, err := parseArgs("-config", "../../examples/stream-only.toml")
	if err != nil || len(o.maps) != 2 || o.maps[0].mode != "stream" || o.maps[1].mode != "datagram" || o.tunAddr != "" {
		t.Fatal("strict stream example", err)
	}
	p, err := o.packetSettings()
	if err != nil || len(p.innerHosts()) != 0 {
		t.Fatal("unexpected address announcement", err)
	}
	o.tunAddr = "10.77.0.3/24,fd77::3/64"
	p, err = o.packetSettings()
	want := []netip.Prefix{netip.MustParsePrefix("10.77.0.3/32"), netip.MustParsePrefix("fd77::3/128")}
	if err != nil || !slices.Equal(p.innerHosts(), want) {
		t.Fatalf("got %v: %v", p.innerHosts(), err)
	}
}

func TestWireMismatchDiagnostic(t *testing.T) {
	var out bytes.Buffer
	h := &handshakeLog{events: &eventLog{current: sink{logger: slog.New(slog.NewJSONHandler(&out, nil))}}}
	h.Write([]byte("handshake: timeout (retrying)"))
	if h.mismatch.Load() || out.Len() != 0 {
		t.Fatal("timeout is not version negotiation")
	}
	err := &crypto.VersionError{PeerMin: 1, PeerMax: 1, Min: 2, Max: 2}
	for range 2 {
		h.Write([]byte("handshake: " + err.Error() + " (retrying)\n"))
	}
	if !h.mismatch.Load() || strings.Count(out.String(), "wire_version_mismatch") != 1 {
		t.Fatal(out.String())
	}
}

type fakeLink struct{ st relay.Stats }

func (f *fakeLink) Stats() relay.Stats { return f.st }
func (f *fakeLink) Paths() []link.PathStat {
	return []link.PathStat{{ID: 1}, {ID: 2, Rate: 1250000, Known: true, Loss: .02, InKnown: true, SRTT: 12 * time.Millisecond}}
}

func TestLinkStats(t *testing.T) {
	f := new(fakeLink)
	s := linkSampler{client: f}
	start := time.Now()
	s.sample(start)
	f.st.BytesUp, f.st.BytesDown = 250000, 2500000
	var out bytes.Buffer
	log := &eventLog{current: sink{logger: slog.New(slog.NewJSONHandler(&out, nil))}}
	log.info("link_stats", s.sample(start.Add(2*time.Second))...)
	var st struct {
		Tx    float64          `json:"relay_tx_mbps"`
		Rx    float64          `json:"relay_rx_mbps"`
		Paths []map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(out.Bytes(), &st); err != nil || st.Tx != 1 || st.Rx != 10 || len(st.Paths) != 2 {
		t.Fatal(out.String(), err)
	}
	if st.Paths[0]["tx_rate_mbps"] != nil || st.Paths[0]["tx_loss_pct"] != nil || st.Paths[1]["tx_loss_pct"] != 2.0 || st.Paths[1]["rx_loss_pct"] != 0.0 || st.Paths[1]["tx_rate_mbps"] != 10.0 || st.Paths[1]["pressed"] != false {
		t.Fatal(st.Paths)
	}
	f.st = relay.Stats{}
	if values := s.sample(start.Add(3 * time.Second)); values[1] != nil || values[3] != nil {
		t.Fatal("counter reset produced a rate", values)
	}
}
