// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
package main

import (
	"flag"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func parseArgs(args ...string) (options, error) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return parseOptions(fs, args)
}
func cfgPath(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "client file.toml")
	if err := os.WriteFile(p, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

const base = `server = "server.test:15300"
target = "[fd09::2]:80"
`

func TestConfigFile(t *testing.T) {
	t.Setenv("TSUBASA_PASSWORD", "")
	file := cfgPath(t, base+`listen = "[::1]:9443"
password = "local#test" # test data
max-conns = 12
paths = 2
max-rate = "40M"
startup-timeout = "4s"
idle-timeout = "0s"
v = true
obfs = true
`)
	o, err := parseArgs("-config", file)
	if err != nil {
		t.Fatal(err)
	}
	if o.password != "local#test" || o.target != "[fd09::2]:80" || o.listen != "[::1]:9443" || o.max != 12 || o.paths != 2 || o.rate != "40M" || o.startup != 4*time.Second || o.idle != 0 || !o.verbose || !o.obfs {
		t.Fatal("wrong file options")
	}
	t.Setenv("TSUBASA_PASSWORD", "env-test")
	o, err = parseArgs("-v=false", "-config="+file, "-paths=1", "-max-conns", "6", "-check")
	if err != nil || o.verbose || o.max != 6 || o.paths != 1 || o.password != "env-test" || !o.check {
		t.Fatal("precedence", err)
	}
}
func TestConfigErrors(t *testing.T) {
	for _, x := range []string{"unknown=1", "version=true", "config=other", "check=true", "paths=0", "paths=[1]", "paths=two", "v=maybe", "max-conns=-1", "idle-timeout=bad", "max-rate=bad", "server=again:22", "password=\"redaction-test", "listen=0.0.0.0:80"} {
		_, err := parseArgs("-config", cfgPath(t, base+x))
		if err == nil || strings.Contains(err.Error(), "redaction-test") {
			t.Errorf("invalid key accepted or leaked: %s", strings.Split(x, "=")[0])
		}
	}
	for _, s := range []string{"", filepath.Join(t.TempDir(), "missing")} {
		if _, err := parseArgs("-config", s); err == nil {
			t.Error("invalid path allowed")
		}
	}
}
func TestConfigPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix mode bits")
	}
	f := cfgPath(t, base+`password = "private-test"`)
	if e := os.Chmod(f, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e := parseArgs("-config", f); e == nil || !strings.Contains(e.Error(), "chmod 600") {
		t.Fatal("expected mode rejection")
	}
}
func TestConfigExampleAndLegacyCLI(t *testing.T) {
	t.Setenv("TSUBASA_PASSWORD", "")
	o, e := parseArgs("-config", "../../examples/tcp.toml", "-check")
	if e != nil || !o.check || o.password != "" {
		t.Fatal(e)
	}
	o, e = parseArgs("-server", "hub.example:15300", "-target", "10.77.0.2:18080")
	if e != nil || o.max != 128 || o.idle != 5*time.Minute {
		t.Fatal(e)
	}
}
