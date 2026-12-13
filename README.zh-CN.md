# TeleVault

[English](README.md) · [MPL-2.0](LICENSE) · [第三方声明](THIRD_PARTY.md)

TeleVault 在 Linux 宿主机上归档你有权保存的 Telegram 媒体。单个 Go 可执行文件提供本地 Vue 网页、维护 SQLite WAL 队列，并调用固定版本 [tdl 0.20.4](https://github.com/iyear/tdl/releases/tag/v0.20.4) 完成导出与下载。宿主机的 Storage Agent 可通过受限 Unix Socket 校验并原子归档暂存文件；应用容器不需要卷密钥或最终目录的访问权。

**当前是待实机验收的开发版。** 请先用可丢弃的测试媒体验证整条链路。暂存区不是备份。仅归档你有权保存的内容，不自动加入群组。

## 快速开始（零配置）

需要 Linux 与 Podman 5+（或 Docker）。镜像已内置网页，首次启动不需要配置文件。默认 Quadlet 单元使用本地镜像：

```bash
podman build -t localhost/televault:dev -f Containerfile .
podman network inspect televault-internal >/dev/null 2>&1 ||
  podman network create --internal televault-internal
podman run -d --name televault --restart=unless-stopped \
  --network televault-internal \
  --publish 127.0.0.1:8080:8080 \
  --volume televault-data:/data:U \
  --volume televault-staging:/staging:U \
  localhost/televault:dev
```

Podman 的 `:U` 会把命名卷调整为镜像用户（10001）可写。Docker 使用此命令时去掉 `:U`；命名卷应从镜像权限初始化，或使用属主 UID 10001 的宿主机目录绑定。

打开 <http://127.0.0.1:8080>。首次访问会创建管理员密码（12–256 个字符）。随后填写 BotFather 令牌、数字形式的 Telegram Owner 与允许用户、SOCKS5 和 WebAPI 代理地址以及存储后端。设置保存在 `/data`（`admin.json`、`management.json`、`tasks.db`）。

容器默认值：

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `TV_LISTEN` | 镜像内 `:8080`；裸二进制 `127.0.0.1:8080` | 容器内 HTTP(S) 监听地址。 |
| `TV_DATA` | `/data` | 持久化状态目录。 |
| `TV_HOST` | 空 | 额外允许的 Host 请求头；浏览器带端口时需一并写入。默认只接受 `localhost`、`127.0.0.1` 和 `[::1]`。 |
| `TV_TLS_CERT`、`TV_TLS_KEY` | 空 | 直接提供 HTTPS。两者需同时指向可读文件。 |
| `TV_STAGES` | 空 | 网页配置可选的额外暂存目录。 |

发布的端口只绑定宿主机回环地址。没有 TLS 和正确的 Host 白名单时，不要发布到公网接口；见[安全](#安全)。

容器以 UID/GID 10001 运行，仅 `/data` 与 `/staging` 可写，镜像内没有 shell。tdl 不随镜像分发；把固定版本挂载到 `/opt/tdl` 后才能下载。网页与队列在没有 tdl 时仍可启动。

## Quadlet

全新安装可以使用以下命令一次性准备独立 tdl、宿主机 Agent、普通目录归档和用户单元，无需编辑 TOML（需要 Go、curl、Podman 和已构建的应用镜像）。默认目标是专用目录 `~/.local/share/televault/archive/Telegram`，不是可卸载存储。已有安装请跳过，使用下方分步说明。代理可以连接已有实例。

```bash
bash scripts/install-quadlet.sh --with-tdl --local-storage
systemctl --user start televault.service
```


Quadlet 提供持久化的 rootless 用户服务，也可选择配置 Podman 自动拉取镜像仓库的更新。

```bash
units="$HOME/.config/containers/systemd"
data="$HOME/.local/share/televault"
mkdir -p "$units" "$data/data" "$data/staging" "$data/tdl"
chmod 700 "$data/data" "$data/staging"
cp deploy/quadlet/vault.network deploy/quadlet/televault.container "$units/"
systemctl --user daemon-reload
systemctl --user start televault.service
loginctl enable-linger "$USER"   # 可选：退出登录后继续运行
journalctl --user -u televault -n 40
```

也可以运行 `bash scripts/install-quadlet.sh` 安装单元并创建私有数据目录；追加 `--image ghcr.io/OWNER/televault:latest` 选择镜像仓库版本，追加 `--with-proxy` 同时安装 v2rayN 单元。

单元仅发布 `127.0.0.1:8080`，挂载 data、staging 与固定版本的 tdl 目录，接入内部网络，根文件系统只读。按需取消注释 `TV_HOST`、TLS、配置文件、密钥或 Storage Agent Socket 等可选行。

默认镜像为 `localhost/televault:dev` 且 `Pull=never`。需要镜像仓库自动更新时，把 `Image=` 改为 `ghcr.io/OWNER/televault:latest`，移除 `Pull=never`，并添加 `AutoUpdate=registry`，然后：

```bash
systemctl --user enable --now podman-auto-update.timer
podman auto-update
```

自动更新需要镜像来自仓库且标签可变。发布工作流只在成功的 `v*` 标签构建中推送 `ghcr.io/<repository>:<version>` 与 `:latest`。

## 代理与 tdl

TeleVault 设计为只通过 SOCKS5 代理访问 Telegram。配套的 [v2rayN WebAPI 8.0.5](https://github.com/2dust/v2rayN/releases/tag/8.0.5) 部署使用校验固定哈希的官方发行包构建独立镜像。管理接口只绑定宿主机回环地址，不要对公网开放管理或 SOCKS 端口。

```bash
rid=linux-x64; if [ "$(uname -m)" = aarch64 ]; then rid=linux-arm64; fi
podman build -f deploy/v2rayn/Containerfile --build-arg RID="$rid" \
  -t localhost/televault-v2rayn:8.0.5 deploy/v2rayn
( set -C; openssl rand -hex 32 > "$HOME/.config/televault/webapi" )
podman secret create televault-webapi "$HOME/.config/televault/webapi"
cp deploy/quadlet/{vault.network,vault-out.network,v2rayn-data.volume,v2rayn.container} "$units/"
systemctl --user daemon-reload
systemctl --user start v2rayn.service
```

应用接入内部网络 `televault-internal`，并以 `v2rayn` 解析代理。已有代理实例：将其以别名 `v2rayn` 连接到 `televault-internal`，然后在网页或 `config.toml` 中填写实际端口。不要给应用添加公网或 host 网络。详见[代理说明](docs/proxy.md)。

安装固定版本的 tdl 并挂载到 `/opt/tdl`：

```bash
tdl_dir="$HOME/.local/share/televault/tdl"
if [ -d "$tdl_dir" ]; then rmdir "$tdl_dir" || exit 1; fi
bash scripts/fetch-tdl.sh "$tdl_dir"
```

Quadlet 单元已挂载该目录。使用一次性容器时追加 `--volume "$HOME/.local/share/televault/tdl:/opt/tdl:ro,z"`。可执行文件路径仅可由部署者配置，网页不能修改。

## Storage Agent

归档由宿主机 Agent 完成：校验暂存文件的大小与摘要，复核挂载卷，再原子提交。应用只通过私有 Unix Socket 调用，不接触宿主机路径或卷密钥。

```bash
go build -o "$HOME/.local/bin/televault-storage" ./cmd/storage-agent
cp -n storage-agent/config.example.toml "$HOME/.config/televault/agent.toml"
cp deploy/systemd/televault-storage.service "$HOME/.config/systemd/user/"
```

编辑 `agent.toml`：把 `staging` 指向挂载到容器 `/staging` 的宿主机目录，并配置一个或多个后端。示例使用 VeraCrypt 卷名模式 `^volume([0-9]+)\.hc$`，请替换为自己的编号规则。`kind = "local"` 仅用于专用普通目录，绝不能用于可卸载存储。试运行可使用 `kind = "local"`、普通 `mount_point` 与 `subdirectory = "Telegram"`。详见[存储说明](docs/storage.md)。

网页只能在后端 `agent.toml` 授权的 `kind`、`scan_dir`、`mount_point` 组合内增删、排序后端；更换目标必须修改宿主机配置并重启 Agent。查看实时状态：

```bash
televault-storage -status -socket "$XDG_RUNTIME_DIR/televault/agent.sock"
```

在 `televault.container` 中取消 Socket 挂载的注释，然后：

```bash
systemctl --user daemon-reload
systemctl --user enable --now televault-storage.service
```

## 网页与 Bot 使用

仅限白名单私聊。每行一条消息链接，最多 10 条。历史下载必须指定 ID 范围（最多 10000 个 ID）或 UTC 日期（最多 31 个日历日），点击确认后执行。`/history` 的链接末尾数字代表话题。文件类型按扩展名筛选。`/node` 仅限 Owner。

```text
https://t.me/channel_name/123
https://t.me/c/123456789/42/567
/album https://t.me/channel_name/123
/history https://t.me/channel_name 100 200 mp4,mkv
/history https://t.me/c/123456789/42 2026-01-01 2026-01-03 jpg
/queue
/pause TASK_ID
/resume TASK_ID
/cancel TASK_ID
/storage
/flush
/status
/node
/node NODE_ID
```

主账号可直接发送或转发文档、视频、音频、照片。主程序不调用 Bot API 下载文件。tdl 导出主账号与 Bot 的消息，核对 Bot 身份、方向、发送秒、说明、类型以及可用的文件名与大小。多条同秒同特征消息可能无法唯一定位，此时拒绝下载，请单独重发或提交原消息链接。不会复用 Bot 消息 ID。相册通过指定消息前后各 10 个 ID 内的同组媒体定位。

## 安全

- 除非有 TLS 反向代理或其他容器需要，否则只发布 `127.0.0.1:8080`。不要发布管理接口或 SOCKS 端口。
- 使用非本地主机名时，把 `TV_HOST` 设为浏览器发送的完整 Host（含端口）；也可在反向代理终止 TLS 并保留原始 Host。
- 直接提供 HTTPS 时，以只读方式挂载证书和私钥，并同时设置 `TV_TLS_CERT`、`TV_TLS_KEY`；文件必须能被 UID 10001 读取。
- 保持 SELinux Enforcing。挂载使用 `:z`/`:Z` 标签；遇到拒绝时检查 AVC、标签与 Socket 属主，不要关闭安全策略。
- 代理保持在内部网络，不要使用 host 网络。
- 不要把凭据放进命令参数、仓库或日志。网页会把 Bot 令牌与代理管理 Key 保存在 `/data`；请保护该目录及其备份。

## 更新与兼容性

- 容器镜像：默认 Quadlet 单元使用本地镜像。使用镜像仓库时启用 `AutoUpdate=registry` 与 `podman-auto-update.timer`，或手动拉取并重启。
- 上游固定版本：`.github/workflows/upstream.yml` 每周运行。`scripts/upstream.sh --update` 下载最新 tdl，核对官方校验和并运行 CLI 契约测试；校验 v2rayN 压缩包与构建元数据并更新固定版本。工作流随后运行完整测试和真实 WebAPI 集成测试，再创建拉取请求。配置 `UPSTREAM_TOKEN` 密钥、设置仓库变量 `UPSTREAM_AUTO_MERGE=true` 并启用仓库自动合并后，可在检查通过后自动合并。
- 手动升级前停止服务，完整备份 data（数据库、会话、管理设置）、暂存、回执、配置及代理数据卷。审查上游 CLI 与 WebAPI 变更。不要混用旧 Python 数据库。

## 恢复与维护

- `Limit` 和 `Threads` 是 tdl 的文件并发数和单文件线程数。同一命名空间串行执行进程。进度按暂存文件大小采样，可能受预分配、并行写入及重试影响，不是网络流量计。未知总大小时不显示 ETA。
- tdl 0.20.4 的 `--continue` 恢复已完成项的逻辑位置，指纹不包含目录。这里持久化导出清单，使用独立任务目录和 `--restart --skip-same`，部分文件重新下载，不承诺字节级续传。暂停和取消不自动销毁原文件。在任务详情中明确选择失败或取消的任务后，可清理其暂存文件。
- `STAGED` 仅表示已暂存。目标不可用时约每分钟重试，`/flush` 提前重查。只有全部文件的归档回执已写入 SQLite 才会 `COMPLETED`，之后再核对摘要和清理。代理故障会停止下载进程并重新排队，Bot 同时离线。
- 升级前停止服务，完整备份 data、暂存、回执、设置及代理数据卷。

## 验证

```bash
(cd web && npm ci && npm run build)
go test ./...
go vet ./...
TDL_TEST_BINARY="$HOME/.local/share/televault/tdl/tdl" go test -count=1 -race ./...
bash tests/smoke/live.sh
bash tests/smoke/live.sh forward
```

后两条命令在已部署、已登录的安装上执行，需要 jq、sqlite3。`forward` 要求人工发送超过 20 MiB 的测试文档并输入任务 ID，验证实际归档回执。其他验收见[清单](docs/acceptance.md)。
