# Deploy tsubasa-forward with tsubasa-tun

[Full client configuration reference](examples/full-config.toml)

This Linux walkthrough uses Tsubasa **301.01** (`v1.301.1`, wire protocol 1) and the independent `tsubasa-forward` client. The example forwards to services on the server's own tunnel address. It does not route the client's whole network, enable NAT or allow traffic between peers.

```text
Client application       tsubasa-forward       tsubasa-tun              Service on hub
127.0.0.1:18080/TCP  ->  one shared session -> hub.example:15300/UDP -> 10.77.0.1:8080/TCP
127.0.0.1:15000/UDP  ->  inner 10.77.0.3/24                           -> 10.77.0.1:5000/UDP
```

## 1. Install and plan addresses

Download the server from [Tsubasa 301.01](https://github.com/AFK-in-RL/tsubasa/releases/tag/v301.01) and the client from [tsubasa-forward v0.2.1](https://github.com/PatchouliTC/tsubasa-forward/releases/tag/v0.2.1). Verify each archive against its own publisher's checksums. The client archive does **not** contain the server. With Go 1.27.3 or later, the server can also be installed using `go install github.com/AFK-in-RL/tsubasa/cmd/tsubasa-tun@v1.301.1`; build the client with `go build -o tsubasa-forward ./cmd/tsubasa-forward` from this repository.

- Use a tunnel subnet that does not overlap your LAN or other VPNs. `10.77.0.1/24` belongs to the **server**. Assign `10.77.0.3/24` to this **client**. Each concurrently active client needs a different address and password. All mappings within this process share them.
- `hub.example:15300` stands for the server's reachable **outer** hostname or IP and UDP port. The client does not register its public IP. Allow this UDP port from authorized networks in the host and provider firewalls. Do not expose application ports publicly for this walkthrough.
- The server needs `/dev/net/tun` and permission to configure its TUN. The default UDP client needs neither root nor a system TUN. Run `tsubasa-tun -version` and `./tsubasa-forward -version` on their respective hosts.

## 2. Configure the server

The commands below assume a new installation with `tsubasa-tun` installed at `/usr/local/bin/tsubasa-tun`. If you already have a service, back up its configuration, add a new peer instead of overwriting other entries, and restart the existing unit rather than starting a second instance.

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
obfs = true
```

This guide enables `streams = true` on the server and `obfs = true` on both ends. All four client examples use the same setting. If you connect to an existing server, match its `obfs` setting; changing it on the server requires updating all clients.

Generate one long random secret per client, for example with `openssl rand -hex 32`. Transfer it privately to that client. Save the following as `/etc/tsubasa/peers.toml`, **replacing the placeholder**:

```toml
[workstation]
password = "REPLACE_WITH_A_UNIQUE_RANDOM_SECRET"
ips = ["10.77.0.3"]
```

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

Start with [tcp.toml](examples/tcp.toml) for the HTTP test. For both TCP and UDP, create `client.toml` as below. Remove the UDP table unless you have a UDP service at `10.77.0.1:5000`. Replace `hub.example` with the actual endpoint. Never put secrets in tracked examples.

```toml
[session]
server = "hub.example:15300"
# password = ""  # Alternative to the TSUBASA_PASSWORD environment variable.

[wire]
transport = "udp"
obfs = true

[packet]
tun-addr = "10.77.0.3/24"
# packet-dns = "10.77.0.1"  # Only if this address actually provides DNS.

[defaults]
mode = "auto"

[udp]
udp-mode = "auto"

[logging]
log-connections = true

[forward-web]
network = "tcp"
listen = "127.0.0.1:18080"
target = "10.77.0.1:8080"

[forward-telemetry]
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

Alternatively, set `password` under `[session]` in the private file and unset `TSUBASA_PASSWORD` before starting. A nonempty environment variable wins. Use `-config` explicitly. The shipped examples reuse the same address: run one at a time. [multi.toml](examples/multi.toml) also assumes services on TCP 9000 and 8443; [udp.toml](examples/udp.toml) assumes DNS on TCP/UDP 53. No sample starts those services.

Before the first start, `./tsubasa-forward -config client.toml -check-runtime` also checks for a nonempty password, resolves the server and temporarily binds the local ports. Do not run this against the ports of an active instance. It does not authenticate or validate the remote route; use the following end-to-end checks for that.

## 4. Verify both paths

In another client terminal, run `curl --noproxy '*' http://127.0.0.1:18080/`. Expect `tsubasa-forward OK` from the temporary HTTP server. For UDP, send a protocol-appropriate request to the mapped local UDP port and verify its reply. A local bind or a successful handshake alone does not test the target.

| Check | Expected result |
| --- | --- |
| `session_established` | `streams=true`, `datagrams=true` when supported; `packet_configured=true` only confirms that an address is configured. |
| Normal operation | `path=stream` for TCP, `path=datagram` for UDP. The server originates the destination sockets. |
| Packet path | Stop the client, restart it with `./tsubasa-forward -config client.toml -mode packet -udp-mode packet`, then repeat the same requests. Expect `path=packet` and the client's inner IP at the hub service. |
| Automatic fallback | On a **separate test server** with `streams=false`, start the unchanged `auto` client. Confirm both paths use packets. Do not disable streams on a shared production server just to test fallback. |

`auto` switches only when the preferred capability is unavailable. It never retries a refused target over another path, replays a request or connects directly. If streams work but packets fail, check the exact peer IP, duplicate addresses, service bind and firewall rules first. Domain targets in packet mode need a tunnel-reachable IPv4 `packet-dns` for A queries. To access another client, review the impact of `client-to-client` first; to reach external networks with packets, configure forwarding and return routing separately.

On Linux, validate edits with `-check` before sending `SIGHUP` to the client. Changes to credentials, endpoint, wire, packet stack or FEC require a restart. Server peer changes require a server restart and can interrupt other sessions. See the [README](README.md#reload-and-logs) for reload boundaries.
