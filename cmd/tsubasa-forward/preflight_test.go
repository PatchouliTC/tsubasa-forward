// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"strings"
	"testing"
)

func TestRuntimeCheck(t *testing.T) {
	t.Setenv("TSUBASA_PASSWORD", "test-only-password")
	busy, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	addr := busy.LocalAddr().String()
	text := "[[session]]\nname=\"hub\"\nserver=\"127.0.0.1:15300\"\npassword-env=\"TSUBASA_PASSWORD\"\n"
	for _, network := range []string{"tcp", "udp"} {
		text += "[[forward]]\nname=\"forward-" + network + "\"\nsession=\"hub\"\nnetwork=\"" + network + "\"\nlisten=\"" + addr + "\"\ntarget=\"target.invalid:53\"\n"
	}
	path := cfgPath(t, text)
	if _, err := parseArgs("-config", path, "-check"); err != nil {
		t.Fatal("offline validation should not bind", err)
	}
	o, err := loadPlan(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkPlan(t.Context(), o, io.Discard); err == nil || !strings.Contains(err.Error(), "forward-udp") {
		t.Fatalf("expected UDP conflict, got %v", err)
	}
	busy.Close()
	for range 2 {
		var out bytes.Buffer
		if err := checkPlan(t.Context(), o, &out); err != nil {
			t.Fatal("probe leaked a listener or resolved an application target", err)
		}
		if !strings.Contains(out.String(), "tcp=1 udp=1") || strings.Contains(out.String(), o.credentials["hub"]) {
			t.Fatal("incorrect runtime status")
		}
	}
	o.credentials["hub"] = ""
	if checkPlan(t.Context(), o, io.Discard) == nil {
		t.Fatal("missing password")
	}
}

func TestCheckFlagsAndFamilies(t *testing.T) {
	if _, err := parseArgs("-check", "-check-runtime"); err == nil {
		t.Fatal("ambiguous checks")
	}
	if _, err := parseArgs("-config", cfgPath(t, base+"check-runtime=true\n")); err == nil {
		t.Fatal("runtime probe must be CLI-only")
	}
	for _, transport := range []string{"udp", "auto", "faketcp"} {
		o := options{server: "[::1]:15300"}
		o.transport = transport
		addresses, err := resolveServers(context.Background(), o)
		if err != nil || len(addresses) != 1 || addresses[0].String() != o.server {
			t.Fatalf("%s: %v", transport, err)
		}
	}
}
