// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReloadRules(t *testing.T) {
	p := cfgPath(t, multi)
	o, err := parseArgs("-config", p, "-max-conns", "17")
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		text string
		ok   bool
	}{{multi + "[wire]\npaths=2", false}, {multi + "[logging]\nreport=10s", false}, {multi + "[logging]\nlog-level=bogus", false}, {multi + "[logging]\nstats-interval=2ms", false}, {multi + "[logging]\nlog-format=json\nlog-connections=true", true}} {
		if err := os.WriteFile(p, []byte(x.text), 0600); err != nil {
			t.Fatal(err)
		}
		n, e := reread(o)
		if (e == nil) != x.ok {
			t.Fatal(x.text, e)
		}
		if e == nil && (n.max != 17 || n.format != "json" || !n.connections) {
			t.Fatal("overrides")
		}
	}
}
func TestLogSwap(t *testing.T) {
	p := filepath.Join(t.TempDir(), "app.log")
	o := options{logOptions: logOptions{level: "info", format: "json", file: p}}
	l := &eventLog{}
	defer l.swap(sink{})
	for i := range 2 {
		s, e := prepareSink(o)
		if e != nil {
			t.Fatal(e)
		}
		l.swap(s)
		l.info("accepted")
		l.info("test", "round", i)
		if i == 0 {
			if e := os.Rename(p, p+".1"); e != nil {
				t.Fatal(e)
			}
		}
	}
	for i, path := range []string{p + ".1", p} {
		b, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		var ev map[string]any
		if json.Unmarshal(b, &ev) != nil || ev["round"] != float64(i) {
			t.Fatal(string(b))
		}
	}
	o.configPath = p
	if _, e := prepareSink(o); e == nil {
		t.Fatal("config overwritten")
	}
}
func TestApplyFailedRetainsListener(t *testing.T) {
	l := &eventLog{}
	defer l.swap(sink{})
	m := newManager(t.Context(), routes{}, l)
	defer m.shutdown()
	o := options{logOptions: logOptions{level: "warn", format: "text"}, max: 3, maps: []mapping{{name: "old", listen: "127.0.0.1:0", limit: 2}}}
	if e := m.apply(o); e != nil {
		t.Fatal(e)
	}
	old := m.ports[o.maps[0].listen]
	busy, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer busy.Close()
	o.max = 1
	o.maps = append(o.maps, mapping{name: "bad", listen: busy.Addr().String()})
	if m.apply(o) == nil || m.max != 3 || m.ports[old.rule.listen] != old {
		t.Fatal("unexpected commit")
	}
}
func TestConcurrentLogSwap(t *testing.T) {
	l := &eventLog{}
	defer l.swap(sink{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 1000 {
			l.info("test", "data", strings.Repeat("a", 10))
		}
	}()
	p := filepath.Join(t.TempDir(), "out")
	for range 15 {
		s, e := prepareSink(options{logOptions: logOptions{file: p, level: "info", format: "text"}})
		if e != nil {
			t.Fatal(e)
		}
		l.swap(s)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("logging stalled")
	}
}
