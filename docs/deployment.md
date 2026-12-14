# Deployment / 部署教程

Use Linux Docker Engine with Compose v2 or rootless Podman 5+ with user systemd. Run from a checkout or release containing `deploy/` and `scripts/`. Production examples pull published images; until a release has been published, use a separately built test tag instead. No application TOML, compiler or external tdl is required at runtime.

在 Linux 上从包含 `deploy/`、`scripts/` 的发行包或仓库根目录执行。以下命令使用已发布的镜像；新版本首次发布前需换成已有的测试镜像标签。容器内默认业务用户为 10001，Rootless Quadlet 使用当前用户映射。首次部署请使用新建的专用空目录。升级请先读[迁移说明](storage.md#upgrade--升级)，不要用新目录替换已有数据。

## Docker Compose

Choose **one** mode. Both default to named volumes. For host directories or mount propagation, first run the following and add `-f deploy/compose/compose.host.yaml` after the selected Compose file on **every** invocation. Do not switch volume types on an existing installation without migrating its contents.

两种模式只选一种。默认使用命名卷，可跳过下面的目录准备。如果需要指定宿主机路径或挂载传播，请先执行以下命令，并在之后每次 Compose 调用时紧跟主文件追加 `-f deploy/compose/compose.host.yaml`。下面按标准 Docker 的容器 UID 10001 创建目录；如有用户命名空间映射，请改用实际宿主机 UID。不要递归更改已有磁盘的属主。

```sh
base="$HOME/.local/share/televault"
mkdir -p "$base"
sudo install -d -m 0700 -o 10001 -g 10001 "$base/data" "$base/staging" "$base/archive"
export TELEVAULT_DATA_HOST="$base/data" TELEVAULT_STAGING_HOST="$base/staging" TELEVAULT_ARCHIVE_HOST="$base/archive"
```

### Standalone / 独立部署

Create a private management key once. Save its value in your password manager for the WebUI. Do not commit it. The standalone proxy has a separate persistent volume. / 首次生成代理管理密钥，安全保存供网页初始化使用；不要在升级时重新生成。代理配置使用独立持久卷。

```sh
(umask 077; set -C; printf 'V2RAYN_WEB_API_KEY=%s\n' "$(openssl rand -hex 32)" > deploy/compose/.env)
docker compose --env-file deploy/compose/.env -f deploy/compose/compose.yaml up -d
```

Read `deploy/compose/.env` in a private terminal to copy the key. Use the same environment and Compose file for subsequent `pull`, `up -d` or `down` commands. Never use `down -v` on data you want to keep. / 请在私密终端读取密钥。更新时保留同样的环境变量和部署文件，不要删除数据卷。

### Existing proxy / 已有代理

Attach the existing proxy container to the isolated application network with alias `v2rayn`. Do not replace the proxy's own outbound network. / 把已有代理接入应用内部网络，保留代理原有的出口网络。

```sh
docker network create --internal televault-internal
docker network connect --alias v2rayn televault-internal YOUR_PROXY_CONTAINER
docker compose -f deploy/compose/compose.existing-proxy.yaml up -d
```

If the network already exists, first check `docker network inspect -f '{{.Internal}}' televault-internal` returns `true`. If the proxy is not a container on this network, provide a restricted gateway to **only** its two endpoints. Do not add general egress to TeleVault. / 非容器代理需由部署者提供仅通往代理端口的受限访问路径，不能给 TeleVault 开放默认外网出口。

## Rootless Podman Quadlet

Use a normal login account with an active user systemd manager. The installer will not overwrite existing units. It creates private directories under `~/.local/share/televault` and installs user units under `~/.config/containers/systemd`. / 在非 root 用户会话运行。安装脚本只创建目录和用户单元，不会覆盖既有单元。

**Standalone / 独立部署**

```sh
mkdir -p "$HOME/.config/televault"
key="$HOME/.config/televault/webapi"
(umask 077; set -C; openssl rand -hex 32 > "$key")
podman secret create televault-webapi "$key"
bash scripts/install-quadlet.sh --with-proxy
systemctl --user start v2rayn.service televault.service
```

**Existing proxy / 已有代理**

```sh
bash scripts/install-quadlet.sh
systemctl --user start televault.service
podman network connect --alias v2rayn televault-internal YOUR_PROXY_CONTAINER
```

Pass `--archive /srv/vault` to select a different dedicated parent. The archive mount uses `rslave` for host-to-container propagation. Ensure the source mount supports it, especially on rootless hosts. See [mount setup and SELinux](storage.md#linux-propagation--挂载传播). For persistence after logout, an administrator can enable lingering for the deployment account. Check `journalctl --user -u televault.service` if startup fails.

可加 `--archive /srv/vault` 指定归档父目录。挂载传播与 SELinux 说明见[存储文档](storage.md)。如需退出登录后继续运行，可为部署账号启用 linger。不要禁用 SELinux 或给应用容器增加挂载权限。

## WebUI access / 网页入口

Open `http://NAS_IP:8086` from your LAN. Compose publishes only a fixed-destination WebUI forwarder; TeleVault remains on the internal-only network and cannot use the forwarder as a general egress proxy. Rootless Quadlet uses Podman's port forwarding. The WebAPI and SOCKS ports are not published.

局域网访问 `http://NAS_IP:8086`。Compose 的入站组件只转发固定 WebUI 地址，应用仍处于内部网络；Quadlet 使用 Podman 端口转发。代理接口不会发布。

Set `TELEVAULT_BIND=127.0.0.1 TELEVAULT_PORT=8086` for a local-only Compose deployment, or set these variables before running the Quadlet installer. For IPv6, use `TELEVAULT_BIND='[::1]'` (loopback) or `TELEVAULT_BIND='[::]'` (all IPv6 interfaces); the host and engine must support IPv6 publishing. For an existing Quadlet edit `PublishPort`, run `systemctl --user daemon-reload`, then `systemctl --user restart televault.service`. An SSH tunnel is optional: `ssh -N -L 8086:127.0.0.1:8086 SERVER`. For remote access use HTTPS and a trusted reverse proxy, not direct exposure to the Internet.

设置 `TELEVAULT_BIND=127.0.0.1` 可仅允许本机访问；安装 Quadlet 前也可设置该变量。IPv6 绑定使用 `[::1]` 或 `[::]`（需宿主机和容器引擎支持）；已安装的 Quadlet 修改 `PublishPort` 后需重载并重启服务。远程访问可使用 SSH 隧道或 HTTPS 反向代理，请勿将管理界面直接暴露公网。

IPv4 and IPv6 literal addresses and localhost are accepted automatically. For DNS names (including LAN hostnames), configure `TELEVAULT_UI_HOST` in Compose or `TV_HOST` in Quadlet as comma-separated names (optionally including ports). A proxy should preserve the original Host. Arbitrary DNS names cannot safely be accepted automatically: an attacker-controlled name could rebind to the NAS and bypass browser same-origin protection.

IP 地址及 localhost 自动允许。域名（包括局域网主机名）需加入 `TELEVAULT_UI_HOST`（Quadlet 使用 `TV_HOST`），逗号分隔；反向代理保留原始 Host。任意域名自动信任会破坏 DNS Rebinding 防护。

## Browser setup / 网页初始化

1. Read the one-time setup token from `docker compose -f deploy/compose/compose.yaml logs televault` or `journalctl --user -u televault.service`, then visit `http://NAS_IP:8086` and create the administrator. / 查看首次启动日志中的初始化令牌，打开局域网地址并创建管理员。
2. Enter `http://v2rayn:5080`, `socks5://v2rayn:10808` and the management key, or the actual internal endpoints. Import a subscription or choose a node, then run the proxy checks. Do not expose management or SOCKS ports publicly. / 填写代理内网地址和管理密钥，选择节点并通过检查。详见[代理说明](proxy.md)。
3. Sign into Telegram, configure the Bot token, numeric owner ID and private-chat allowlist. Select staging limits, the default target name and its storage policy. Run checks and start. / 登录 Telegram、填写 Bot 和用户信息，设置暂存容量、目标和策略，完成自检后启动。
4. Test with one small permitted file. Compare the staged and final sizes, check the task receipt and verify the host file directly under the configured archive target directory. / 用小文件确认目标目录、任务回执和最终内容均正确。

`TV_HOST` accepts comma-separated trusted hostnames or exact host:port entries. `TV_TLS_CERT` and `TV_TLS_KEY` enable direct HTTPS. `TV_DATA` defaults to `/data`; `TV_STAGES` adds deployment-approved staging paths. Keep `/data` and backups private: they contain credentials and sessions. / 不要把管理网页直接暴露到公网；数据和备份含凭据与会话，须严格限制权限。

## Release / 发布

The repository workflow uses `GITHUB_TOKEN` with package write permission for GHCR. For Docker Hub, configure Actions secrets `DOCKERHUB_USERNAME` and `DOCKERHUB_TOKEN` with push access to `televault` and `televault-v2rayn`. Never pass registry credentials as image build arguments. Stable version tags publish `latest`; main builds use `edge`. Both include full commit SHA tags. Pin the deployment to a verified digest when reproducibility matters.

GHCR 使用工作流自带的 `GITHUB_TOKEN`。Docker Hub 需配置上述两个 Actions Secrets，令牌须有两个镜像仓库的推送权限。发布后检查双架构清单、许可证和对应源码可用性，并按需要将 GHCR 包设为公开。需要固定版本时用摘要部署；不要把仓库凭据写入镜像或 Compose 文件。镜像更新前备份 `/data` 和 `/staging`。

### Administrator setup token

A new instance requires a one-time setup token before an administrator can be
created. The generated token is printed in the first startup log; protect the
logs. Until setup completes, it is also stored as `/data/setup-token` (mode
0600) in the data volume. An operator with container access can retrieve it,
for example, with `docker cp <container>:/data/setup-token ./setup-token` or
`podman cp <container>:/data/setup-token ./setup-token`; protect and delete the
local copy afterward. Existing administrators do not need a token.

Alternatively set `TV_SETUP_TOKEN` or mount a secret and set
`TV_SETUP_TOKEN_FILE` to its path. Supply a cryptographically random token of
at least 32 bytes; only one source may be set. The persisted token takes
precedence on restart. Creating the administrator consumes it; deleting the
admin database is not a supported reset procedure.
