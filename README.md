# tsubasa-forward

[简体中文](README.zh-CN.md)

> **Upgrading from v0.3.0.** The client configuration has changed. Back up your v0.3.0 binary and configuration together. Start with [the new examples](examples/groups.toml) and run `-check` before switching.

Forward v0.4.2 bundles Tsubasa `v1.312.25` (Wire 2) and accepts existing v0.4.x configurations. Existing 310 hubs remain compatible; use 312.25 on both ends for the new transport and Datagram repair features.

| Server | Forward download | Wire protocol |
| --- | --- | --- |
| Tsubasa 310.x / 312.25 | [v0.4.2](https://github.com/PatchouliTC/tsubasa-forward/releases/tag/v0.4.2) · Stable | 2 |
| Tsubasa 310.x | [v0.3.0](https://github.com/PatchouliTC/tsubasa-forward/releases/tag/v0.3.0) · Previous configuration format | 2 |
| Tsubasa 300 / 301 | [v0.2.1](https://github.com/PatchouliTC/tsubasa-forward/releases/tag/v0.2.1) · Legacy (no longer maintained) | 1 |

Check both binaries with `-version` before upgrading. Packet fallback cannot bridge different wire versions.

An independent client built on [Tsubasa](https://github.com/AFK-in-RL/tsubasa).
This is not an official Tsubasa release. Building from source requires Go 1.27.5 or later.

Forward local TCP connections and UDP datagrams to fixed destinations through
one or more independent Tsubasa clients. Listeners bind only to loopback. The client needs neither a
system TUN adapter nor a SOCKS proxy. Other processes on the same host can use
these listeners.

> [!WARNING]
> **Client memory:** For light use, budget at least **200 MiB per Forward instance**, in addition to the OS and other services. In Linux/amd64 tests with default settings, a 128 MiB limit without swap caused the kernel to kill the client after startup, even with one 10 Mbit/s upload. Concurrent connections and slow targets can require more. This is sizing guidance, not an enforced minimum.

> [!IMPORTANT]
> **We strongly recommend reading the [full configuration example](examples/full-config.toml) and running `tsubasa-forward` with `-config`.** Copy the example to `client.toml`, keep only the mappings you need, and replace the example addresses. Run `./tsubasa-forward -config client.toml -check` before starting.

See the [server and client deployment guide](DEPLOYMENT.md) for a matching
`tsubasa-tun` server, peer and client. The default examples enable automatic packet
fallback. The client address must be authorized by the peer's `ips` entry.

## Run a TCP forward

Copy [tcp.toml](examples/tcp.toml) to `./config.toml`, edit the endpoints, and set the environment variable named by `password-env`.

```sh
go build -o tsubasa-forward ./cmd/tsubasa-forward
./tsubasa-forward -check
./tsubasa-forward
```
Replace `hub.example:15300` with a `tsubasa-tun` server running with `-streams` (add `-obfs` on 310 hubs for these examples)
and `10.77.0.1:8080` with a service reachable from that server. Connect your
application to `127.0.0.1:18080`. In stream mode the server opens a new connection to the
fixed target. A local connection alone does not confirm that the target is
reachable. For TLS, the application still needs to verify the service's name.

## Configure mappings

Start with [one TCP listener](examples/tcp.toml), [several TCP
listeners](examples/multi.toml), [TCP and UDP on the same port](examples/udp.toml), or [stream-only](examples/stream-only.toml) for a peer with `ips = "none"`.
Copy the example to a private file, replace the example addresses, then run:

```sh
./tsubasa-forward -config client.toml -check
./tsubasa-forward -config client.toml
```

`-check` validates the configuration without binding ports, resolving names or
authenticating. It warns if an explicitly named password variable is unset. Each session must specify exactly one of `password-env` and `password`. For a literal password, restrict the file on Unix (`chmod 600 client.toml`). No environment variable is applied implicitly.
For local checks **before starting**, run `./tsubasa-forward -config client.toml -check-runtime`
instead of `-check`. It requires a nonempty password, resolves only the tunnel
server within the startup timeout and briefly binds all configured TCP and UDP
listeners together. An existing instance on those ports will cause a conflict.
It releases the ports on exit and does not authenticate, resolve application
targets, or test peer permissions, tunnel DNS, reachability or FakeTCP privileges.

Use `[[session]]` and `[[forward]]` arrays with unique `name` values. Each mapping explicitly references its session via `session`, even with one group. See [the two-group plan](examples/groups.toml). Names use `[a-z][a-z0-9_-]{0,31}`. `network` defaults to TCP. The default file is `./config.toml`. CLI options: `-config`, `-check`, `-check-runtime`, `-version`, `-h`; no business overrides.
| Network | Mode field | Preferred path | Packet path |
| --- | --- | --- | --- |
| TCP | `mode` | `stream`: one reliable stream per connection | `packet`: TCP over tunnel IP packets |
| UDP | `mode` | `datagram`: one datagram flow per local peer | `packet`: UDP over tunnel IP packets |

Both modes default to `auto`: try the preferred path first and use packets
only if that capability is unavailable. Dial failures, timeouts and resets do
not replay data or trigger a direct connection. A strict `stream` or `datagram`
mapping prevents startup if its capability is unavailable. `transport` selects
the underlying wire independently of these modes.

- Packet mode and packet fallback require a unique, authorized `tun-addr`.
  The client starts a userspace IP stack on first use. For domain targets,
  configure a tunnel-reachable IPv4 `session.packet.dns` for A queries. For IPv6
  targets add an IPv6 prefix after the IPv4 prefix, separated by a comma.
  Access beyond the server requires appropriate forwarding and routing.
- When accessing another tunnel client, the server must allow client-to-client
  traffic. Streams and datagram flows use the server's source address. Use
  packets if the peer needs to see the client's tunnel address.
- UDP preserves message boundaries, not delivery or order. Oversized datagrams
  and packets exceeding queue limits may be dropped. Only fixed unicast
  destinations are supported.
- `[global]` caps all `max-conns` and `max-flows`. Session and mapping limits never enlarge a parent budget. `[defaults.wire]`, `[defaults.stream]`, `[defaults.packet]`, `[defaults.fec]`, `[defaults.tcp]` and `[defaults.udp]` supply defaults. Corresponding `[session.*]` tables override individual fields. Use `tun-addr` and `dns` only under `[session.packet]`. A mapping can override `mode` and `idle-timeout` for its protocol.
## Migrating from v0.3.0

Replace `[session]` with `[[session]]` and add `name`. Replace each `[forward-NAME]` or top-level listener with `[[forward]]`, `name` and `session`. Move shared settings under `[defaults.*]`, then override individual fields under `[session.*]`. Replace `udp-mode` and `udp-idle-timeout` with `mode` and `idle-timeout` on UDP mappings. Move forwarding and logging flags into TOML. Select credentials explicitly. The server and peer file formats do not change.

## Named sessions

See [groups.toml](examples/groups.toml). Every group owns its credentials, relay client, optional Packet stack and path sampler. A group is not an individual wire handshake. New sessions are initialized with serialized password derivation and at most two concurrent attempts. `startup-timeout` covers DNS and the initial handshake, not time in the queue or key derivation; cancellation may need to wait for an in-progress handshake to return.

**Standby groups:** The configuration needs at least one forward in total, but a group can have none. A standby group still connects, reserves its identity and consumes resources. To move the last mapping, change its `session` to an already started group and reload. There is no automatic failover between groups.

At least one group must be required (the default). Required groups must start before forwarding. A group with `required = false` retries initial connection failures in the background. Its ports stay reserved; until it starts, TCP accepts are closed and UDP datagrams are dropped. No traffic is reassigned to another group. Missing credentials and invalid local settings are configuration errors even for optional groups. The relay handles reconnection after startup.

Global, group and listener limits all apply. `max-rate` is per session, not a process-wide rate. When interval logging is enabled, `stats` reports process totals, `session_stats` reports admissions per group and `link_stats` reports paths scoped to that group. `started` means the client completed initialization, not that a target is reachable.

## Run as a Linux systemd service

The [example unit](examples/tsubasa-forward.service) runs as a dedicated non-root user. It assumes `transport = "udp"` and unprivileged loopback ports such as 18080. One service can run multiple session groups. It does not grant extra privileges for FakeTCP. Linux archives include the unit under `examples/` from v0.4.2 onward.

For a **first install**, run these commands from the directory containing the Linux binary and `examples/`. Skip account creation or file initialization if they already exist; `install` overwrites existing files.

```sh
sudo useradd --system --user-group --no-create-home --shell /usr/sbin/nologin tsubasa-forward
sudo install -m 0755 ./tsubasa-forward /usr/local/bin/tsubasa-forward
sudo install -d -o root -g tsubasa-forward -m 0750 /etc/tsubasa-forward
sudo test -e /etc/tsubasa-forward/config.toml || sudo install -o root -g tsubasa-forward -m 0640 examples/tcp.toml /etc/tsubasa-forward/config.toml
sudo touch /etc/tsubasa-forward/forward.env
sudo chown root:root /etc/tsubasa-forward/forward.env
sudo chmod 0600 /etc/tsubasa-forward/forward.env
sudoedit /etc/tsubasa-forward/config.toml /etc/tsubasa-forward/forward.env
```

Edit the hub, inner address and targets. Keep `password-env` in the group-readable TOML; do not put literal passwords there or in the unit. In `forward.env`, set one `NAME=value` per session credential without `export`, e.g. `TSUBASA_PASSWORD='replace-with-real-password'`. For the [multi-session example](examples/groups.toml), set both `FORWARD_JP_PASSWORD` and `FORWARD_HK_PASSWORD`. Leave `[logging]` `file` empty or unset for journald.

```sh
sudo install -m 0644 examples/tsubasa-forward.service /etc/systemd/system/tsubasa-forward.service
sudo systemctl daemon-reload
sudo systemctl enable --now tsubasa-forward
sudo systemctl status tsubasa-forward
sudo journalctl -u tsubasa-forward -n 50 -f
```

The unit retries failed processes after 10 seconds. `active` means the process started; check for `application_ready` and the relevant `session_established` events. After mapping edits, run `sudo systemctl reload tsubasa-forward` and check for `reload_applied` or `reload_rejected`. Use `sudo systemctl restart tsubasa-forward` after changing the environment file, session identity or transport. For unit edits, run `sudo systemctl daemon-reload` before restarting. To stop and disable autostart, run `sudo systemctl disable --now tsubasa-forward`.

## Reload and logs

On Linux, send `SIGHUP` to reread the same file for mappings, limits and logging. If validation, binding a new port or opening the log fails, the
previous runtime configuration stays active. Session, transport, packet stack,
FEC, stream tuning and `report` changes require a restart.

A mapping can move between existing started groups. Changed membership, identity or required status needs a restart. Existing TCP connections keep their original sessions and targets, even when a listener is
removed. Changing a UDP session, target, mode or mapping name retires affected flows;
in-flight replies can be lost. Lowering a limit does not evict existing flows.

After the initial handshake, the `session_established` info event reports `wire_version`, local
`client_version` and `tsubasa_library`, the configured server and transport,
and negotiated `streams` and `datagrams` capabilities. `packet_configured`
means an inner address was supplied, not that fallback is active. The server's
release number is not advertised.

## Migrating to wire 2

Upgrade both endpoints together. The client logs `wire_version` on startup and
surfaces `wire_version_mismatch` when the upstream handshake reports incompatible
versions. It does not downgrade. Remove `failover` and `cc-compete`: neither key is accepted.

The client announces only its configured host addresses (/32 and /128), not
its entire subnet. For a server peer with `ips = "none"`, use the
[stream-only example](examples/stream-only.toml) without a tunnel address.
That peer cannot use packet fallback.

With `stats-interval` enabled, `link_stats` reports interval rates in decimal
Mbit/s from relay byte counters, **not** application goodput or wire utilization.
Each path reports smoothed RTT, variation, queue delay, directional loss and
`tx_rate_mbps`. If `pressed=false`, the rate is an observation, not a capacity
estimate. Neither value measures available download bandwidth. Unknown rates
and loss appear as `null` in JSON. The existing `stats` event is unchanged.

## Logging and statistics

Logs default to stderr. `format = "json"` under `[logging]` writes one event per line. A
`logging.file` must be a private regular file; `SIGHUP` reopens it after rotation.
Verbose logs can include network addresses. `stats-interval` enables process
counters. TCP byte totals are updated when connections end. UDP `sent` counts
local submissions, not confirmed deliveries.

Each TCP `connection_error` includes a `reason` and the underlying `error`.
The cumulative `failed_by_reason` map sums to `failed` (absent keys are zero).
It separates `client_reset`, `target_reset`, `socket_reset` (side unknown),
`connection_refused`, `connect_timeout`, `idle_timeout`, `io_timeout`,
`stream_unavailable`, `session_interrupted`, `stream_reset`, `open_error`
and `io_error`. A client cancellation still counts. A stream reset alone does
not prove that a target reset its socket. Stream close/reset classification is
best effort because the relay API does not export those error types.
Shutdown, admission rejections and UDP counters remain separate from TCP failures.

Process statistics include `goroutines`, cumulative `gc_cycles` and
`heap_objects_bytes` (Go heap objects, not total resident memory).

## Releases

Download the archive for your OS and CPU from [GitHub Releases](https://github.com/PatchouliTC/tsubasa-forward/releases). The v0.4.2 archive contains the executable, six examples, the deployment guide, both READMEs and license notices. Download `SHA256SUMS` alongside the archive. On Linux, run `sha256sum --ignore-missing -c SHA256SUMS` before extracting it.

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
