# Changelog

## v0.4.2 — Tsubasa 312.25

- Update Tsubasa to `v1.312.25` (Go 1.27.5+). Wire 2 and the Forward TOML schema are unchanged. Existing 310 hubs remain compatible.
- Accept IPv6 hub addresses and multiple paths for `auto` and `faketcp`. Use 312.25 at both ends for the new transport behavior and dedicated UDP Datagram repairs. Delivery is still not guaranteed.
- Refresh the six TOML examples with defaults and inheritance notes. Linux archives now include a systemd unit for unprivileged UDP transport.

## v0.4.1 — Tsubasa 310.34

- Update Tsubasa from `v1.310.29` to `v1.310.34` for stream processing improvements. Wire 2 and the v0.4.0 configuration remain unchanged. Existing 310-series hubs do not need a simultaneous upgrade.

## v0.4.0 — Named session groups

- Run multiple independent Tsubasa sessions in one process. Bind TCP and UDP forwards by name, with separate credentials, optional Packet stacks, diagnostics and limits.
- Keep spare sessions connected with zero mappings. At least one forward and one required group are needed overall. Optional groups retry independently and never redirect traffic.
- On Linux, reassign mappings to started groups with `SIGHUP`. Existing TCP connections stay on the original route; affected UDP flows retire. Changing group membership or identity requires a restart.
- **Breaking change from v0.3.0:** Back up the old binary and configuration together. Use `[[session]]` and `[[forward]]`, select credentials explicitly and move forwarding flags into TOML. Run `-check` before switching. See [migration steps](README.md#migrating-from-v030) and [the two-group example](examples/groups.toml).
- Requires Tsubasa 310.29 (Wire 2). Wire 1 / v0.2.1 is legacy and no longer maintained.
- Runtime validation focused on Linux amd64 with UDP transport. Other targets are cross-built. Multi-session FakeTCP and high-PPS UDP were not separately qualified.

## v0.4.0-rc.1 — Named session groups (pre-release)

- Run independent Tsubasa clients in one process. Bind TCP and UDP mappings explicitly to named sessions, with per-session credentials, defaults, Packet stacks and diagnostics.
- Required groups gate startup. Optional groups retry in the background without redirecting traffic. Process, group and mapping limits apply together.
- SIGHUP can reassign mappings to started groups. Existing TCP stays on its original route; affected UDP flows retire. Changing group membership or identity requires a restart.
- **Breaking:** Replace old client files and forwarding flags with `[[session]]` and `[[forward]]` TOML. Both protocols use `mode` and `idle-timeout`. Default path: `./config.toml`. See [migration steps](README.md#migrating-from-v030) and [the new example](examples/groups.toml).
- Tsubasa 310.29 (Wire 2) is unchanged. Wire 1 / v0.2.1 is a legacy release, no longer maintained.

## v0.3.0 — wire 2

- Target Tsubasa 310.29. Both endpoints must speak wire 2. Keep v0.2.1 for 300/301 servers.
- Announce only configured host addresses and add a stream-only example for `ips = "none"`.
- Surface incompatible handshakes and report relay rates and per-path measurements alongside interval statistics.
- Warn about obsolete `failover` and `cc-compete=false`; reject `cc-compete=true`.

## v0.2.1 — legacy (Wire 1)

- Stay on wire protocol 1 with Tsubasa 301.01 (`v1.301.1`). Use this line with 300/301 servers, not 310 (wire 2).
- Include upstream stream cleanup after loss, packet FEC improvements and the four-slot frame parser for received and rebuilt packets.
- The deployment guide and examples now enable `obfs` on both ends. Existing client defaults are unchanged; match your server.

## v0.2.0

- Add a TCP `reason` to `connection_error` and cumulative `failed_by_reason` to `stats`. Retain the original error and total failure count.

- Update Tsubasa to 300.05 (Go module v1.300.5); wire protocol 1 is unchanged.

- Add `-check-runtime` to resolve the tunnel server and check local TCP/UDP binds without starting a session. Keep `-check` offline.
- Include goroutine count, GC cycles and heap object bytes in process statistics.
- Test listener rollback, UDP source isolation, late responses, half-close and recovery after a server restart on loopback.
- Ship the server deployment guide and align all examples with automatic packet fallback.

## v0.1.0-rc.1

- Forward TCP and unicast UDP to fixed targets over one shared Tsubasa client.
- Prefer reliable streams or datagrams, with optional userspace packet fallback.
- Configure multiple loopback listeners and per-mapping limits in TOML.
- Reload mappings and application logs with SIGHUP on Linux.
- Report connection and flow counters in text or JSON logs.
