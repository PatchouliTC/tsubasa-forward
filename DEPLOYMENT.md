# Deploy tsubasa-forward with tsubasa-tun

[Full client configuration reference](examples/full-config.toml)

This Linux walkthrough uses Tsubasa **312.25** (`v1.312.25`, wire protocol 2) and the independent `tsubasa-forward` client. The example forwards to services on the server's own tunnel address. It does not route the client's whole network, enable NAT or allow traffic between peers.

```text
Client application       tsubasa-forward       tsubasa-tun              Service on hub
127.0.0.1:18080/TCP  ->  one shared session -> hub.example:15300/UDP -> 10.77.0.1:8080/TCP
127.0.0.1:15000/UDP  ->  inner 10.77.0.3/24                           -> 10.77.0.1:5000/UDP
```

## 1. Install and plan addresses

> [!WARNING]
> **Client memory:** Budget at least **200 MiB per Forward instance** for light use, separate from the OS and other services. This is a starting point, not a hard limit to set. With a 128 MiB limit and no swap, the default client was OOM-killed after startup in a single 10 Mbit/s upload test on Linux/amd64. If using a container or systemd memory limit, check peak usage under realistic concurrency and slow targets, including socket buffers. A successful handshake does not verify memory headroom.

When upgrading from 0.2.x or 0.3.x, follow the [client migration guide](README.md#migrating-from-v030). The new client rejects `failover` and `cc-compete`. Back up the old configuration and keep a matching wire 1 client/server pair available for rollback.

Use [Tsubasa 312.25](https://github.com/AFK-in-RL/tsubasa/releases/tag/v312.25) with [Forward v0.4.2](https://github.com/PatchouliTC/tsubasa-forward/releases/tag/v0.4.2). Existing 310 hubs remain compatible with the UDP example when their obfs setting matches. The [v0.3.0 release guide](https://github.com/PatchouliTC/tsubasa-forward/blob/v0.3.0/DEPLOYMENT.md) uses a different client schema. Verify each archive against its publisher's checksums and confirm both binaries report wire protocol 2 with `-version`. For a 300/301 server, use [the legacy v0.2.1 Wire 1 guide](https://github.com/PatchouliTC/tsubasa-forward/blob/v0.2.1/DEPLOYMENT.md) instead. With Go 1.27.5 or later, the server can also be installed using `go install github.com/AFK-in-RL/tsubasa/cmd/tsubasa-tun@v1.312.25`; build the client with `go build -o tsubasa-forward ./cmd/tsubasa-forward` from this repository.

- Use a tunnel subnet that does not overlap your LAN or other VPNs. `10.77.0.1/24` belongs to the **server**. Assign `10.77.0.3/24` to this **client**. Each concurrently active client needs a different address and password. Mappings within one named session share that identity. For [multiple hubs](examples/groups.toml), set each password variable separately. Never let concurrent clients claim the same inner IP on a shared hub, even through different DNS names or ports.
- `hub.example:15300` stands for the server's reachable **outer** hostname or IP and UDP port. The client does not register its public IP. Allow this UDP port from authorized networks in the host and provider firewalls. Do not expose application ports publicly for this walkthrough.
- The server needs `/dev/net/tun` and permission to configure its TUN. The default UDP client needs neither root nor a system TUN. Run `tsubasa-tun -version` and `./tsubasa-forward -version` on their respective hosts.

## 2. Configure the server

The commands below assume a new installation with `tsubasa-tun` installed at `/usr/local/bin/tsubasa-tun`. If you already have a service, back up its configuration, add a new peer instead of overwriting other entries, and reload the peer file in the existing service rather than starting a second instance.

Create `/etc/tsubasa` with restricted access. Save the following **server** config as `/etc/tsubasa/tun.toml`:

```toml
mode = "server"
listen = "0.0.0.0:15300"
transport = "udp"
tun = "tsub0"
tun-addr = "10.77.0.1/24"
peers = "/etc/tsubasa/peers.toml"
multi = true
streams = true
client-to-client = false
gateway = false
fec = false
```

Keep `streams = true` on the server. All client examples use `obfs = true`; a 312.25 server detects it per client. For a 310 hub, match its `obfs` setting. Use `multi = true` for shared hubs (`peers` implies it) and assign unique inner addresses.

Generate one long random secret per client, for example with `openssl rand -hex 32`. Transfer it privately to that client. Save the following as `/etc/tsubasa/peers.toml`, **replacing the placeholder**:

```toml
[workstation]
password = "REPLACE_WITH_A_UNIQUE_RANDOM_SECRET"
ips = ["10.77.0.3"]
```

For a stream-only peer, replace the `ips` line with `ips = "none"`, keep `streams = true` on the server, and use [stream-only.toml](examples/stream-only.toml) instead of the packet-capable client below. Do not configure `tun-addr` for that peer. The server will refuse packet traffic. For an addressed peer the client advertises only the individual host addresses (/32 and /128), not the network prefixes.

`ips` authorizes inner **source** addresses, not destinations. A bare IPv4 address means `/32`; do not grant the whole `/24` to one client. `peers` does not assign an address via DHCP. Do not set a global server password or server-side `TSUBASA_PASSWORD` if only listed peers should authenticate. The peer name is a server-side label, not a client login field.

```sh
sudo chmod 600 /etc/tsubasa/tun.toml /etc/tsubasa/peers.toml
sudo env -u TSUBASA_PASSWORD /usr/local/bin/tsubasa-tun -config /etc/tsubasa/tun.toml
```

Leave the server running. In another terminal, confirm `ip -br addr show tsub0` shows `10.77.0.1/24` and `ss -lun` lists UDP 15300. Start the intended application **after** the TUN exists. To test TCP without an existing service, serve only a temporary directory, not your working directory:

```sh
webroot=$(mktemp -d)
printf 'tsubasa-forward OK\n' > "$webroot/index.html"
python3 -m http.server 8080 --bind 10.77.0.1 --directory "$webroot"
```

Only run the temporary service in a trusted test environment and stop it after testing. A service bound only to `127.0.0.1` does not listen on `10.77.0.1`. Permit the intended tunnel traffic in the host firewall and retain application authentication. The server's `streams` feature is not a target allowlist; enforce any required destination restrictions separately.

## 3. Configure the client

For an addressed peer, start with [tcp.toml](examples/tcp.toml) for the HTTP test. For both TCP and UDP, create `client.toml` as below. Remove the UDP table unless you have a UDP service at `10.77.0.1:5000`. Replace `hub.example` with the actual endpoint. Never put secrets in tracked examples.

```toml
[[session]]
name = "hub"
server = "hub.example:15300"
password-env = "TSUBASA_PASSWORD"

[session.wire]
transport = "udp"
obfs = true

[session.packet]
tun-addr = "10.77.0.3/24"

[logging]
connections = true

[[forward]]
name = "web"
session = "hub"
listen = "127.0.0.1:18080"
target = "10.77.0.1:8080"

[[forward]]
name = "telemetry"
session = "hub"
network = "udp"
listen = "127.0.0.1:15000"
target = "10.77.0.1:5000"
```
Supply the **same secret as `[workstation]`**, not a server-wide password. In Bash:

```bash
chmod 600 client.toml
read -r -s -p 'Peer password: ' TSUBASA_PASSWORD; echo
export TSUBASA_PASSWORD
./tsubasa-forward -config client.toml -check && ./tsubasa-forward -config client.toml
unset TSUBASA_PASSWORD
```

Alternatively, replace `password-env` under `[[session]]` with `password` in the private file. Without `-config`, Forward reads `./config.toml`. The examples overlap in their listeners or tunnel addresses: run one at a time. [multi.toml](examples/multi.toml) also assumes services on TCP 9000 and 8443; [udp.toml](examples/udp.toml) assumes DNS on TCP/UDP 53. No sample starts those services.

Before the first start, `./tsubasa-forward -config client.toml -check-runtime` also checks for a nonempty password, resolves the server and temporarily binds the local ports. Do not run this against the ports of an active instance. It does not authenticate or validate the remote route; use the following end-to-end checks for that.

## 4. Verify your selected paths

For `ips = "none"`, check only the normal stream and datagram paths below. Expect `packet_configured=false`; do not force packets or disable streams for that peer. The fallback tests require an addressed peer.

Set `connections = true` under `[logging]` to see per-connection paths. In a second terminal, run `curl --noproxy '*' http://127.0.0.1:18080/`. Expect `tsubasa-forward OK` from the temporary HTTP server. For UDP, send a protocol-appropriate request to the mapped local UDP port and verify its reply. A local bind or a successful handshake alone does not test the target.

| Check | Expected result |
| --- | --- |
| `session_established` | `streams=true`, `datagrams=true` when supported; `packet_configured=true` only confirms that an address is configured. |
| Normal operation | `path=stream` for TCP, `path=datagram` for UDP. The server originates the destination sockets. |
| Packet path | Stop the client, set `mode = "packet"` in both mappings and restart it, then repeat the same requests. Expect `path=packet` and the client's inner IP at the hub service. |
| Automatic fallback | On a **separate test server** with `streams=false`, start the unchanged `auto` client. Confirm both paths use packets. Do not disable streams on a shared production server just to test fallback. |

`auto` switches only when the preferred capability is unavailable. It never retries a refused target over another path, replays a request or connects directly. If streams work but packets fail, check the exact peer IP, duplicate addresses, service bind and firewall rules first. Domain targets in packet mode need a tunnel-reachable IPv4 `session.packet.dns` for A queries. To access another client, review the impact of `client-to-client` first; to reach external networks with packets, configure forwarding and return routing separately.

On Linux, validate edits with `-check` before sending `SIGHUP` to the client. Changes to credentials, endpoint, wire, packet stack or FEC require a restart. On a 310 or 312 server with `-peers`, send `SIGHUP` to the server process to reload the peer file. Changed or removed peers lose their sessions. This does not reload the whole server configuration. If `-control` is configured, `POST /v1/reload` performs the same peer reload; keep the management interface private. See the [README](README.md#reload-and-logs) for reload boundaries.
