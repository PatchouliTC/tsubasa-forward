# Changelog

## Unreleased

- Forward TCP and unicast UDP to fixed targets over one shared Tsubasa client.
- Prefer reliable streams or datagrams, with optional userspace packet fallback.
- Configure multiple loopback listeners and per-mapping limits in TOML.
- Reload mappings and application logs with SIGHUP on Linux.
- Report connection and flow counters in text or JSON logs.
