# tsubasa-forward

[简体中文](README.zh-CN.md)

**Compatibility:** v0.2.1 uses Tsubasa 301.01 (wire 1) for 300/301 servers. It cannot connect to 310 servers (wire 2). Packet fallback does not change the handshake version.

An independent client built on [Tsubasa](https://github.com/AFK-in-RL/tsubasa).
This is not an official Tsubasa release. Building from source requires Go 1.27.3 or later.

Forward local TCP connections and UDP datagrams to fixed destinations through
one tsubasa client. Listeners bind only to loopback. The client needs neither a
system TUN adapter nor a SOCKS proxy. Other processes on the same host can use
these listeners.

> [!IMPORTANT]
> **We strongly recommend reading the [full configuration example](examples/full-config.toml) and running `tsubasa-forward` with `-config`.** Copy the example to `client.toml`, keep only the mappings you need, and replace the example addresses. Run `./tsubasa-forward -config client.toml -check` before starting.

See the [server and client deployment guide](DEPLOYMENT.md) for a matching
`tsubasa-tun` server, peer and client. All examples enable automatic packet
fallback. The client address must be authorized by the peer's `ips` entry.

## Run a TCP forward from the command line

From the repository root, with `TSUBASA_PASSWORD` set to the password for your
server, run:

```sh
go build -o tsubasa-forward ./cmd/tsubasa-forward
./tsubasa-forward -server hub.example:15300 -listen 127.0.0.1:18080 \
  -target 10.77.0.1:8080 -mode auto -tun-addr 10.77.0.3/24 -obfs
```

Replace `hub.example:15300` with a `tsubasa-tun` server running with `-streams -obfs`
and `10.77.0.1:8080` with a service reachable from that server. Connect your
application to `127.0.0.1:18080`. In stream mode the server opens a new connection to the
fixed target. A local connection alone does not confirm that the target is
reachable. For TLS, the application still needs to verify the service's name.

## Configure mappings

Start with [one TCP listener](examples/tcp.toml), [several TCP
listeners](examples/multi.toml), or [TCP and UDP on the same port](examples/udp.toml).
Copy the example to a private file, replace the example addresses, then run:

```sh
./tsubasa-forward -config client.toml -check
./tsubasa-forward -config client.toml
```

`-check` validates the configuration without binding ports, resolving names or
authenticating. It warns if no password is set. A nonempty `TSUBASA_PASSWORD`
overrides `password` in the file. On Unix, a file with a `password` key must
not grant access to the group or others (`chmod 600 client.toml`).

For local checks **before starting**, run `./tsubasa-forward -config client.toml -check-runtime`
instead of `-check`. It requires a nonempty password, resolves only the tunnel
server within the startup timeout and briefly binds all configured TCP and UDP
listeners together. An existing instance on those ports will cause a conflict.
It releases the ports on exit and does not authenticate, resolve application
targets, or test peer permissions, tunnel DNS, reachability or FakeTCP privileges.

Each TCP `connection_error` includes a `reason` and the underlying `error`.
The cumulative `failed_by_reason` map sums to `failed` (absent keys are zero).
It separates `client_reset`, `target_reset`, `socket_reset` (side unknown),
`connection_refused`, `connect_timeout`, `idle_timeout`, `io_timeout`,
`stream_unavailable`, `session_interrupted`, `stream_reset`, `open_error`
and `io_error`. A client cancellation still counts. A stream reset alone does
not prove that a target reset its socket. Stream close/reset classification is
best effort because Tsubasa 301.01 does not export those error types.
Shutdown, admission rejections and UDP counters remain separate from TCP failures.

Process statistics include `goroutines`, cumulative `gc_cycles` and
`heap_objects_bytes` (Go heap objects, not total resident memory).

Use the project's TOML subset: scalar keys and single-level tables. Either set
`listen`, `target` and optionally `network` at the top level, or use one
`[forward-NAME]` table per listener. Do not mix the two forms. `network` defaults
to `tcp`. Each table needs its own `listen` and `target`. Use `[addr]:port`
for IPv6. Run `-h` for flag names and defaults.

| Network | Mode field | Preferred path | Packet path |
| --- | --- | --- | --- |
| TCP | `mode` | `stream`: one reliable stream per connection | `packet`: TCP over tunnel IP packets |
| UDP | `udp-mode` | `datagram`: one datagram flow per local peer | `packet`: UDP over tunnel IP packets |

Both modes default to `auto`: try the preferred path first and use packets
only if that capability is unavailable. Dial failures, timeouts and resets do
not replay data or trigger a direct connection. A strict `stream` or `datagram`
mapping prevents startup if its capability is unavailable. `transport` selects
the underlying wire independently of these modes.

- Packet mode and packet fallback require a unique, authorized `tun-addr`.
  The client starts a userspace IP stack on first use. For domain targets,
  configure a tunnel-reachable IPv4 `packet-dns` for A queries. For IPv6
  targets add an IPv6 prefix after the IPv4 prefix, separated by a comma.
  Access beyond the server requires appropriate forwarding and routing.
- When accessing another tunnel client, the server must allow client-to-client
  traffic. Streams and datagram flows use the server's source address. Use
  packets if the peer needs to see the client's tunnel address.
- UDP preserves message boundaries, not delivery or order. Oversized datagrams
  and packets exceeding queue limits may be dropped. Only fixed unicast
  destinations are supported.
- `[defaults]` sets TCP defaults and the global `max-conns`. `[udp]` sets UDP
  defaults and the global `max-flows`. Per-mapping limits apply in addition to
  the global limits. Explicit mode and idle-timeout flags override all mappings
  of the corresponding network.

## Reload and logs

On Linux, send `SIGHUP` to a process started with `-config` to reload mappings,
limits and application logging. The process reuses the original command-line
arguments. If validation, binding a new port or opening the log fails, the
previous runtime configuration stays active. Session, transport, packet stack,
FEC, stream tuning and `report` changes require a restart.

Existing TCP connections keep their original targets, even when a listener is
removed. Changing a UDP target, mode or mapping name retires affected flows;
in-flight replies can be lost. Lowering a limit does not evict existing flows.

After the initial handshake, the `session_established` info event reports local
`client_version` and `tsubasa_library`, the configured server and transport,
and negotiated `streams` and `datagrams` capabilities. `packet_configured`
means an inner address was supplied, not that fallback is active. The server's
release number is not advertised.

Logs default to stderr. `log-format = "json"` writes one event per line. A
`log-file` must be a private regular file; `SIGHUP` reopens it after rotation.
Verbose logs can include network addresses. `stats-interval` enables process
counters. TCP byte totals are updated when connections end. UDP `sent` counts
local submissions, not confirmed deliveries.

## Releases

Download the archive for your OS and CPU from [GitHub Releases](https://github.com/PatchouliTC/tsubasa-forward/releases). Each archive contains the executable, four configuration examples, both READMEs and license notices. Download `SHA256SUMS` alongside the archive. On Linux, run `sha256sum --ignore-missing -c SHA256SUMS` before extracting it.

For maintainers: pushing a version tag such as `v0.1.0` runs CI and publishes Linux, Windows and macOS builds for amd64 and arm64. Tags such as `v0.1.0-rc.1` publish a prerelease. Branch pushes and pull requests only run checks. To build archives locally without publishing, run `bash scripts/package.sh v0.1.0` on Linux with an empty `dist/` directory. The tag sets the client version, not the Tsubasa library version.

## Tests

```sh
go test -race ./cmd/tsubasa-forward
go vet ./cmd/tsubasa-forward
```

## License and attribution

This project is distributed under the [PolyForm Noncommercial License 1.0.0](LICENSE).
It uses [Tsubasa](https://github.com/AFK-in-RL/tsubasa). The packet originator
is adapted from [Yamabiko's userspace network stack](https://github.com/AFK-in-RL/yamabiko/blob/v300.04/internal/netstack/originate.go).
See [NOTICE](NOTICE) and [third-party licenses](THIRD-PARTY-LICENSES.txt).
Include those files and the license when redistributing binaries.
