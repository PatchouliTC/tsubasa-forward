# Changelog

## v0.3.0 — wire 2

- Target Tsubasa 310.29. Both endpoints must speak wire 2. Keep v0.2.1 for 300/301 servers.
- Announce only configured host addresses and add a stream-only example for `ips = "none"`.
- Surface incompatible handshakes and report relay rates and per-path measurements alongside interval statistics.
- Warn about obsolete `failover` and `cc-compete=false`; reject `cc-compete=true`.

## v0.2.1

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
