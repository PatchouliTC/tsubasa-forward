# Changelog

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
