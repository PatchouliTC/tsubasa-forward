// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
package main

import (
	"bytes"
	"errors"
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
	c, err := parseCommand(fs, args)
	if err != nil {
		return options{}, err
	}
	p, err := loadPlan(c.path, c.check)
	if err != nil {
		return options{}, err
	}
	if len(p.groups) != 1 {
		return options{}, errors.New("test helper requires one group")
	}
	o := p.groups[0].opts
	o.logOptions, o.configPath = p.logging, p.configPath
	o.password = p.credentials[o.sessionName]
	return o, nil
}
func reread(o options) (options, error) {
	n, err := parseArgs("-config", o.configPath)
	if err != nil {
		return options{}, err
	}
	if sessionChanged(o, n) {
		return options{}, errors.New("restart required")
	}
	return n, nil
}
func cfgPath(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "client file.toml")
	if err := os.WriteFile(p, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

const base = `[[session]]
name="main"
server="server.test:15300"
password="private-test"
[[forward]]
name="web"
session="main"
listen="[::1]:9443"
target="[fd09::2]:80"
`
const two = `[global]
max-conns=32
[defaults]
keepalive="12s"
[defaults.wire]
obfs=true
paths=2
[defaults.udp]
idle-timeout="45s"
[[session]]
name="jp"
server="jp.example:15300"
password-env="LAB_JP"
keepalive="0s"
[session.wire]
obfs=false
[session.packet]
tun-addr="10.77.0.3/24"
[[session]]
name="hk"
server="hk.example:15300"
password-env="LAB_HK"
required=false
[session.udp]
mode="datagram"
idle-timeout="30s"
[[forward]]
name="web"
session="jp"
listen="127.0.0.1:8000"
target="10.77.0.1:80"
idle-timeout="0s"
[[forward]]
name="dns"
session="hk"
network="udp"
listen="127.0.0.1:8000"
target="10.88.0.1:53"
idle-timeout="15s"
`

func TestConfigFile(t *testing.T) {
	t.Setenv("TSUBASA_PASSWORD", "not-a-default")
	t.Setenv("LAB_JP", "secret-jp")
	t.Setenv("LAB_HK", "secret-hk")
	p, err := loadPlan(cfgPath(t, two), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.rules) != 2 || len(p.groups) != 2 || p.rules[0].group != p.groups[0] || p.rules[1].group != p.groups[1] {
		t.Fatal("wrong bindings")
	}
	a, b := p.groups[0].opts, p.groups[1].opts
	if a.password != "" || b.password != "" || p.credentials["jp"] != "secret-jp" || p.credentials["hk"] != "secret-hk" || a.obfs || !b.obfs || a.paths != 2 || b.paths != 2 || a.keepalive != 0 || b.keepalive != 12*time.Second || a.max != 32 || b.tunAddr != "" {
		t.Fatal("incorrect inheritance or credential isolation")
	}
	if p.rules[0].rule.idle != 0 || p.rules[1].rule.idle != 15*time.Second || p.rules[1].rule.mode != "datagram" || b.udpIdle != 30*time.Second || a.udpIdle != 45*time.Second {
		t.Fatal("mapping overrides leaked")
	}
	var out bytes.Buffer
	p.print(&out)
	if strings.Contains(out.String(), "secret-") || !strings.Contains(out.String(), "session=hk") {
		t.Fatal("unsafe or incomplete summary")
	}
}

func TestStandbyAndGlobalPlan(t *testing.T) {
	const standby = `[[session]]
name="backup"
server="backup.test:15300"
password-env="LAB_BACKUP"
`
	const logging = "[logging]\nstats-interval=\"3s\"\n"
	t.Setenv("LAB_BACKUP", "test-only")
	path := cfgPath(t, logging+standby+base)
	p, err := loadPlan(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.byName) != 2 || len(p.byName["backup"].opts.maps) != 0 || p.byName["main"] != p.rules[0].group {
		t.Fatal("incorrect standby index")
	}
	r := newRegistry(t.Context(), p, &eventLog{})
	defer r.close()
	o := r.listeners(p)
	if o.configPath != path || o.interval != 3*time.Second || p.groups[0].opts.configPath != "" {
		t.Fatal("logging or file path is not process-scoped")
	}
	var summary bytes.Buffer
	p.print(&summary)
	if !strings.Contains(summary.String(), "standby:") {
		t.Fatal("missing standby hint")
	}
	// Change declaration order and move the last listener off main.
	next, err := loadPlan(cfgPath(t, logging+strings.Replace(base, `session="main"`, `session="backup"`, 1)+standby), false)
	if err != nil {
		t.Fatal(err)
	}
	if p.replacement(next) != nil || r.listeners(next).maps[0].group != r.groups["backup"] || len(next.byName["main"].opts.maps) != 0 {
		t.Fatal("moving the last forward changed group identity")
	}
}

func TestStandbyStillValidated(t *testing.T) {
	const idle = "[[session]]\nname=\"spare\"\nserver=\"spare.test:15300\"\npassword-env=\"LAB_SPARE\"\n"
	for _, body := range []string{idle, base + idle + `startup-timeout="0s"`, base + idle + "[session.wire]\npaths=0", base + idle + "[session.packet]\ntimeout=\"0s\"", strings.Replace(base, `name="main"`, "name=\"main\"\nrequired=false", 1)} {
		if _, err := loadPlan(cfgPath(t, body), true); err == nil {
			t.Error("invalid plan accepted")
		}
	}
	t.Setenv("LAB_SPARE", "")
	if _, err := loadPlan(cfgPath(t, base+idle), false); err == nil || !strings.Contains(err.Error(), "LAB_SPARE") {
		t.Fatal("missing standby credential diagnostic", err)
	}
}

func TestConfigErrors(t *testing.T) {
	for _, x := range []string{base + "unknown=1", base + "mode=\"datagram\"", base + "max-conns=0", base + "idle-timeout=\"bad\"", base + "password=\"redaction-test", base + "listen=\"0.0.0.0:80\"", `[session]
server="example:123"`, two + "max-conns=1", two + "[defaults.packet]\ntun-addr=\"10.0.0.2/24\"", strings.Replace(two, `name="hk"`, `name="jp"`, 1), strings.Replace(two, `name="dns"`, `name="web"`, 1), strings.Replace(two, `session="hk"`, `session="missing"`, 1), strings.Replace(two, `network="udp"`, `network="tcp"`, 1), strings.Replace(two, `name="jp"`, "name=\"jp\"\nrequired=false", 1), strings.Replace(two, `password-env="LAB_JP"`, "password=\"redaction-test\"\npassword-env=\"LAB_JP\"", 1), strings.Replace(strings.Replace(two, "hk.example", "JP.example", 1), "[session.udp]", "[session.packet]\ntun-addr=\"10.77.0.3/32\"\n[session.udp]", 1)} {
		if _, err := loadPlan(cfgPath(t, x), true); err == nil || strings.Contains(err.Error(), "redaction-test") {
			t.Error("invalid configuration accepted or secret leaked")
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
	f := cfgPath(t, base)
	if err := os.Chmod(f, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := parseArgs("-config", f); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatal("expected mode rejection")
	}
}
func TestCLIAndExamples(t *testing.T) {
	t.Setenv("TSUBASA_PASSWORD", "")
	t.Setenv("LAB_JP", "")
	t.Setenv("LAB_HK", "")
	if _, err := loadPlan(cfgPath(t, two), false); err == nil {
		t.Fatal("missing credentials")
	}
	for _, name := range []string{"tcp", "udp", "multi", "full-config", "stream-only", "groups"} {
		if _, err := loadPlan("../../examples/"+name+".toml", true); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile("config.toml", []byte(base), 0600); err != nil {
		t.Fatal(err)
	}
	o, err := parseArgs()
	if err != nil || o.password != "private-test" || o.maps[0].target != "[fd09::2]:80" {
		t.Fatal("default config", err)
	}
	for _, flag := range []string{"-server", "-mode", "-target", "-transport", "-v", "-log-level", "-password"} {
		if _, err := parseArgs(flag, "value"); err == nil {
			t.Error(flag)
		}
	}
}
