# tsubasa-forward

[English](README.md)

> **从 v0.3.0 升级：** 客户端配置格式已变更。请一起备份 v0.3.0 程序和配置，参考[新版示例](examples/groups.toml)迁移，执行 `-check` 后再切换。

Forward v0.4.2 内置 Tsubasa `v1.312.25`（Wire 2），沿用 v0.4.x 配置。已有 310 服务端仍可使用；要使用新版传输和 Datagram 修复能力，建议两端都升级至 312.25。

| 服务端版本 | Forward 下载 | 握手协议 |
| --- | --- | --- |
| Tsubasa 310.x / 312.25 | [v0.4.2](https://github.com/PatchouliTC/tsubasa-forward/releases/tag/v0.4.2) · 正式版 | Wire v2 |
| Tsubasa 310.x | [v0.3.0](https://github.com/PatchouliTC/tsubasa-forward/releases/tag/v0.3.0) · 旧配置格式 | Wire v2 |
| Tsubasa 300 / 301 | [v0.2.1](https://github.com/PatchouliTC/tsubasa-forward/releases/tag/v0.2.1) · 旧版本（不再维护） | Wire v1 |

升级前请在两端执行 `-version` 核对协议版本，Packet 自动回退不能跨协议代际。

基于 [Tsubasa](https://github.com/AFK-in-RL/tsubasa) 的独立非官方端口转发客户端。多个本地 TCP、UDP 单播端口可以按名称绑定到不同的会话。只监听回环地址，不需要客户端系统 TUN 或 SOCKS 代理。同一主机上的其他进程也能访问这些端口。

> [!WARNING]
> **客户端内存：** 轻负载下，建议为每个 Forward 实例至少预留 **200 MiB**，系统和其他服务的占用另计。Linux/amd64 实测中，使用默认配置、无 Swap 且内存限额为 128 MiB 时，即使只有一条 10 Mbps 上传连接，客户端也可能在启动成功后被系统终止（OOM）。并发连接较多或目标读取缓慢时需要更多内存。此建议不是程序强制执行的启动门槛。

> [!IMPORTANT]
> **强烈建议使用者阅读[完整参考配置](examples/full-config.toml)，并以配置文件模式（`-config`）运行。** 请将示例复制为 `client.toml`，只保留需要的映射，替换示例地址后再用 `-check` 校验。

首次部署请先看[服务端、Peer 与客户端部署指南](DEPLOYMENT.md)。所有示例都启用 `obfs = true`，310 服务端需匹配此设置，312.25 服务端会按客户端自动识别。服务端保留 `streams = true`，自动回退示例中的 `tun-addr` 必须与服务端授权的 `ips` 匹配。若 Peer 为 `ips = "none"`，请直接使用[纯流示例](examples/stream-only.toml)，不要填写 `tun-addr`。

## 快速开始

下载发布包后，解压并在解压目录运行，跳过第一行编译命令。仅从源码构建时需要 Go 1.27.5 或更高版本。

```sh
go build -o tsubasa-forward ./cmd/tsubasa-forward
./tsubasa-forward -version
./tsubasa-forward -config examples/tcp.toml -check
```

选择 [TCP 单端口](examples/tcp.toml)、[多端口](examples/multi.toml) 或 [同端口 TCP/UDP](examples/udp.toml) 示例，复制为本地配置 `client.toml`，再替换服务端地址、目标及隧道地址。请勿在示例中填写真实凭据。

```sh
./tsubasa-forward -config client.toml -check
./tsubasa-forward -config client.toml
```

`-check` 只检查配置，不启动监听、不解析域名、不验证远端身份。每组须显式选择 `password-env` 或 `password`，不能同时配置。环境变量不再隐式覆盖密码。Unix 上含 `password` 键的文件需限制权限，例如 `chmod 600 client.toml`。

启动前可单独执行 `./tsubasa-forward -config client.toml -check-runtime`。该选项与 `-check` 互斥：要求已填写密码，在启动超时内解析服务端地址，同时短暂绑定全部 TCP/UDP 端口，成功或失败后释放。已运行实例占用同一端口时会报告冲突。不会解析业务目标、连接服务端或验证密码、Peer 地址授权、隧道内 DNS、业务可达性或 FakeTCP 权限。热重载前仍应使用 `-check`。

TCP 的 `connection_error` 保留原始 `error`，并新增 `reason`。累计 `failed_by_reason` 各项之和等于 `failed`，未出现的类别视为零。客户端取消仍计入失败；正常停机、限额拒绝及 UDP 错误不计入 TCP 失败。

- `client_reset`、`target_reset`、`socket_reset`：本地应用侧、目标侧或方向无法确定的连接重置/断管。
- `connect_timeout`、`idle_timeout`、`io_timeout`：建连、空闲或读写超时。
- `connection_refused`、`stream_unavailable`：明确的连接拒绝或缺少流能力。
- `session_interrupted`、`stream_reset`：流连接关闭或单流重置。上游 relay API 未公开对应错误类型，按已知错误识别；无法仅靠流重置判断目标拒绝或复位。
- `open_error`、`io_error`：未归类的打开失败或传输错误。

进程统计中的 `goroutines` 为当前协程数，`gc_cycles` 为累计 GC 周期数，`heap_objects_bytes` 为 Go 堆对象占用，不等于 RSS。

## 选择转发路径

| 业务 | 优先路径 | 备用路径 |
| --- | --- | --- |
| TCP | `mode = "stream"`：每条连接一个可靠流 | `mode = "packet"`：隧道内 TCP/IP |
| UDP | `mode = "datagram"`：每个本地来源一个数据报流 | `mode = "packet"`：隧道内 UDP/IP |

默认 `auto` 只在远端不具备对应能力时回退，不会因目标拒绝、超时或连接重置而重放数据或改走直连。严格 `stream` 或 `datagram` 映射要求服务端支持相应能力并开启 `-streams`。`transport` 选择底层承载，与业务模式独立。

- 使用 Packet 或自动回退时，分配服务端授权且唯一的 `tun-addr`。用户态协议栈按需启动。域名目标需配置隧道内可达的 IPv4 `session.packet.dns` 用于 A 查询；IPv6 目标需要额外的内部 IPv6 地址。访问外网还需出口转发和路由支持。
- 目标为另一隧道客户端时，服务端需允许客户端互访。Stream 和 Datagram 使用服务端的源地址；如对端需要识别隧道内源 IP，选择 Packet。
- UDP 保持消息边界，不保证到达或有序。超过队列或报文预算的数据报可能丢弃。不支持广播和组播。
- 本地端口连通不等于远端目标连接成功。应用层 TLS 仍应验证真实业务域名。

## 从 v0.3.0 迁移

将 `[session]` 改为 `[[session]]` 并填写 `name`。每个 `[forward-NAME]` 或顶层端口改为 `[[forward]]`，显式填写 `name` 和 `session`。公共参数放入 `[defaults.*]`，按组在 `[session.*]` 中覆盖。UDP 映射原有的 `udp-mode`、`udp-idle-timeout` 改为 `mode`、`idle-timeout`。业务和日志参数移入 TOML，凭据来源须显式指定。服务端和 Peer 文件格式不变。

## 会话与故障隔离

参见[双组示例](examples/groups.toml)。每组有独立身份、relay 客户端、按需 Packet 栈和链路统计。启动时密码派生串行，最多同时处理两组启动尝试。`startup-timeout` 计入 DNS 与首次握手，不含排队和密码派生；取消时需等待进行中的握手退出。

**备用组：** 整份配置至少保留一条映射，单个组允许零映射。备用组仍会建立连接、占用身份和资源。将最后一条映射的 `session` 改为已启动的其他组并重载即可切换，无需占位端口。不会自动跨组切换。

至少一个组必须为必需组（默认 `required = true`）。所有必需组就绪后才开始转发。可选组首次启动失败时后台退避重试，不阻塞其他组；尚未启动时仍保留本地端口，TCP 接入即关闭，UDP 计数丢弃，不更换出口。可选组也必须提供合法配置和凭据。启动成功后由上游管理重连，不保证旧 TCP 跨服务端重启续传。

`max-conns`、`max-flows` 同时受进程、组、映射三层限制；`max-rate` 按组计算。开启周期日志后，`stats` 为进程总计，`session_stats` 为每组准入状态，`link_stats` 按会话报告路径。`started` 只表示初始连接已建立过，不保证业务目标可达。

## Linux 下用 systemd 常驻运行

[服务单元示例](examples/tsubasa-forward.service)使用非 root 账户，适用于 `transport = "udp"` 和非特权回环端口（如 18080）。一个服务即可运行多个会话组。示例不授予 FakeTCP 所需的额外权限。从 v0.4.2 起，Linux 发布包的 `examples/` 目录内已包含此单元。

首次安装时，在包含 Linux 可执行文件和 `examples/` 的目录执行以下命令。已有同名服务账户或配置时，跳过对应的创建步骤，避免覆盖现有文件。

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

在 TOML 中修改 Hub 地址、内部地址和业务目标，保留 `password-env`，不要在这份 0640 的配置里写明文密码。把对应变量写入 `forward.env`，每行一个 `名称=值`，不写 `export`。例如单组填写 `TSUBASA_PASSWORD='替换为实际密码'`；使用[多组示例](examples/groups.toml)时，分别填写 `FORWARD_JP_PASSWORD` 和 `FORWARD_HK_PASSWORD`。不要把密码写进服务单元。保留 `[logging]` 的 `file = ""` 或省略该字段，让 journald 收集日志。

```sh
sudo install -m 0644 examples/tsubasa-forward.service /etc/systemd/system/tsubasa-forward.service
sudo systemctl daemon-reload
sudo systemctl enable --now tsubasa-forward
sudo systemctl status tsubasa-forward
sudo journalctl -u tsubasa-forward -n 50 -f
```

服务异常退出后等待 10 秒重启。`active` 只表示进程已启动，请在日志中确认 `application_ready` 和对应的 `session_established`。修改映射后执行 `sudo systemctl reload tsubasa-forward`，再检查 `reload_applied` 或 `reload_rejected`。修改环境文件、会话身份或线路参数后使用 `sudo systemctl restart tsubasa-forward`；修改单元文件后先执行 `sudo systemctl daemon-reload` 再重启。停用并取消自启：`sudo systemctl disable --now tsubasa-forward`。

## 配置与重载

使用标准 TOML `[[session]]` 与 `[[forward]]`，都要填 `name`，每条映射必须写 `session` 引用。名称各自唯一，格式 `[a-z][a-z0-9_-]{0,31}`。默认读取当前目录的 `config.toml`，CLI 只保留 `-config`、`-check`、`-check-runtime`、`-version` 和帮助。见[多组示例](examples/groups.toml)。

`[global]` 设进程上限，组和映射限额不能扩大父级预算。`[defaults.wire]` 等模板由 `[session.wire]` 等同名子表逐字段覆盖，未填写的字段继承，显式 false/0 不丢失。`tun-addr`、`dns` 只能放在 `[session.packet]`。映射按协议继承 tcp/udp 子表，再覆盖 `mode` 和 `idle-timeout`。TCP/UDP 可以使用同一本地端口。
Linux 下可向运行中的进程发送 `SIGHUP`。解析校验、绑定新端口或打开日志失败时保留原运行配置。映射可切换到已启动的其他组；已有 TCP 连接保留旧组及目标，UDP 换组、改名、改目标或改模式会清理对应流，可能丢失在途响应。降低限额不会踢掉已有连接。增删会话组或修改 required、凭据、底层传输、Packet 栈、FEC、Stream 参数或 `report` 需要重启。

初次握手成功后，`session_established` 信息日志会列出本地客户端和 Tsubasa 库版本、配置的服务器和传输方式，以及实际协商的 `streams` 和 `datagrams` 能力。`packet_configured` 仅表示已配置隧道内地址，不代表已发生回退。远端不通告其发布版本。

日志默认写入标准错误。`[logging]` 的 `format = "json"` 逐行输出 JSON，`logging.file` 应为私有普通文件；轮转后可发送 `SIGHUP` 重新打开。详细日志可能包含网络地址。`stats-interval` 控制累计统计；TCP 字节在连接结束后结算，UDP `sent` 只表示提交给底层，不代表远端已收到。

## 迁移至 Wire v2

两端须同步升级。启动日志增加 `wire_version`，上游明确报告协议不兼容时会输出 `wire_version_mismatch`，不会自动降级。请删除旧配置的 `failover` 和 `cc-compete`。两者在新配置中均会报错。

客户端只向 Hub 通告本机配置的 `/32`、`/128` 地址，不通告整个网段。如果服务端 Peer 设置 `ips = "none"`，请使用[纯流配置](examples/stream-only.toml)，不配置内部地址，也不支持 Packet 回退。

开启 `stats-interval` 后另有 `link_stats` 事件。`relay_tx_mbps`、`relay_rx_mbps` 是上游 relay 字节计数的区间速率，不等于应用有效吞吐或实际线路占用。每条路径独立提供平滑 RTT、波动、队列时延、双向丢包和 `tx_rate_mbps`。`pressed=false` 时只能说明实际观测到的本端发送速率，不能当作链路容量；这也不是对端的下行带宽预测。未知速率和丢包在 JSON 中为 `null`。

## 发布与下载

在 [GitHub Releases](https://github.com/PatchouliTC/tsubasa-forward/releases) 选择对应系统和架构的压缩包，同时下载 `SHA256SUMS`。Linux 下可在同一目录运行 `sha256sum --ignore-missing -c SHA256SUMS` 校验后再解压。v0.4.2 包内含可执行程序、六份配置示例、部署指南、双语文档和许可声明。

维护者推送 `v0.1.0` 形式的标签后，CI 通过才会发布 Linux、Windows 和 macOS 的 amd64、arm64 构建。`v0.1.0-rc.1` 形式的标签会标记为预发布。普通分支推送及 PR 只执行检查。要在 Linux 本地试打包，请确保 `dist/` 为空，执行 `bash scripts/package.sh v0.1.0`，不会发布到 GitHub。标签只指定客户端版本，不改变 Tsubasa 库版本。

## 许可与来源

项目采用 [PolyForm Noncommercial 1.0.0](LICENSE)。Packet 网络栈改编自 [Yamabiko](https://github.com/AFK-in-RL/yamabiko/blob/v300.04/internal/netstack/originate.go)。分发时请一并保留许可、[版权声明](NOTICE) 和 [第三方许可](THIRD-PARTY-LICENSES.txt)。
