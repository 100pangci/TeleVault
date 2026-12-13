# TeleVault

[English](README.md) · [MPL-2.0](LICENSE) · [第三方声明](THIRD_PARTY.md)

面向 Linux NAS 的 Telegram 媒体归档服务。Go Bot 负责交互和 SQLite WAL 队列，独立的 [tdl 0.20.4](https://github.com/iyear/tdl/releases/tag/v0.20.4) 负责主账号登录、导出与下载。应用只接入内部网络，Telegram 流量经 SOCKS5 转发。宿主机 Storage Agent 通过 Unix Socket 接收暂存标识，负责校验并归档。主容器不需要解锁权限或最终目录的访问权。

**当前是待实机验收的开发版。** 不要把暂存区当作已有备份。首次使用请先用可丢弃的测试媒体验证整条链路。仅归档你有权保存的内容，不自动加入群组。

## Fedora Server / Rootless Podman

需要 Go 1.27.5、Podman 5+、systemd 用户服务、curl、tar、openssl。以同一个非 root 用户在仓库根目录执行以下命令，保持同一个 Bash 会话。生产环境建议加密暂存、数据及回执目录，暂存区使用独立配额。已有部署不要重复初始化或覆盖配置。

### 1. 构建和配置

```bash
umask 077
cfg="$HOME/.config/televault"
root="$HOME/.local/share/televault"
units="$HOME/.config/containers/systemd"
mkdir -p "$cfg/secrets" "$root/data" "$root/staging" "$root/receipts" \
  "$units" "$HOME/.config/systemd/user" "$HOME/.local/bin"
go build -o "$HOME/.local/bin/televault-storage" ./cmd/storage-agent
podman build -t localhost/televault:dev -f Containerfile .
bash scripts/fetch-tdl.sh "$root/tdl"
cp -n config.example.toml "$cfg/config.toml"
cp -n storage-agent/config.example.toml "$cfg/agent.toml"
cp deploy/systemd/televault-storage.service "$HOME/.config/systemd/user/"
cp deploy/quadlet/vault.network "$units/"
```

编辑 `$cfg/config.toml`：把 `Owner` 改为随后登录的数字 Telegram 用户 ID，并在 `Users` 中列出。其他获准用户也能提交由主账号访问的链接，请只授权可信用户。默认示例拒绝启动。用安全编辑器把 BotFather 颁发的令牌写入 `$cfg/secrets/bot`，权限 0600。不要将密钥放进命令参数、仓库或日志。

编辑 `$cfg/agent.toml`：`staging` 和 `state_dir` 分别填入 `$root/staging`、`$root/receipts` 展开后的宿主机绝对路径。TOML 不展开变量。`id` 必须与应用 `Backend` 一致。先用 `kind = "local"`、独立的普通目录 `mount_point` 和 `subdirectory = "Telegram"` 测试，移除 `scan_dir`、`pattern`、`number_group`。**可卸载的目标不能使用 local。** VeraCrypt 配置见[存储说明](docs/storage.md)。示例按 `^大好き([0-9]+)\.hc$` 的第一捕获组取数字最大值，不按名称或修改时间。挂载、卸载由用户在宿主机操作。

### 2. 选择代理部署方式

配套部署使用官方 [v2rayN WebAPI 8.0.5 预发行版](https://github.com/2dust/v2rayN/releases/tag/8.0.5) 独立镜像，校验固定哈希，仅发布回环管理端口。不要对公网开放管理或代理端口。

```bash
rid=linux-x64; if [ "$(uname -m)" = aarch64 ]; then rid=linux-arm64; fi
podman build -f deploy/v2rayn/Containerfile --build-arg RID="$rid" \
  -t localhost/televault-v2rayn:8.0.5 deploy/v2rayn
( set -C; openssl rand -hex 32 > "$cfg/secrets/webapi" )
podman secret create televault-webapi "$cfg/secrets/webapi"
cp deploy/quadlet/{vault-out.network,v2rayn-data.volume,v2rayn.container} "$units/"
systemctl --user daemon-reload
systemctl --user start v2rayn.service
```

已有实例：跳过上述配套构建，执行 `systemctl --user daemon-reload && systemctl --user start vault-network.service`，将已有代理容器以别名 `v2rayn` 连接到 `televault-internal`，并把管理 Key 写入 `$cfg/secrets/webapi`。也可在内部网络提供受限转发器连接独立服务器。按实际端口修改 `Socks` 和 `WebAPI`，不要给应用添加外网或 host 网络。详见[代理说明](docs/proxy.md)。

可使用官方 WebUI 配置节点。也可以将 HTTPS 订阅地址写入 `$cfg/secrets/subscription`（0600），只在导入时保留该文件。将 NODE_ID 换成实际节点标识。首次启动没有可用代理时须在宿主机操作，因为 Bot 本身无法直连。

```bash
bash scripts/admin.sh subscribe /run/secrets/subscription
bash scripts/admin.sh nodes
bash scripts/admin.sh switch NODE_ID
bash scripts/admin.sh health
```

### 3. 登录和运行

```bash
televault-storage -config "$cfg/agent.toml" -check
bash scripts/admin.sh check
bash scripts/login.sh qr                 # or: bash scripts/login.sh code
cp deploy/quadlet/televault.container "$units/"
systemctl --user daemon-reload
systemctl --user start televault.service
journalctl --user -u televault -u televault-storage -n 40
```


登录和服务不可同时占用会话。要重新登录，先停止 `televault.service`。如需退出登录后继续运行，可按本机策略启用 `loginctl enable-linger`。保留 SELinux Enforcing，容器仅挂载所需的目录；遇到拒绝时检查 AVC、目录标签、Socket 同 UID 和服务运行用户，不要绕过安全策略。WebAPI 与主程序可独立重启。

## 使用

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

## 恢复、排障与升级

- `Limit` 和 `Threads` 是 tdl 的文件并发数和单文件线程数。同一命名空间串行执行进程。进度按暂存文件大小采样，可能受预分配、并行写入及重试影响，不是网络流量计。未知总大小时不显示 ETA。
- tdl 0.20.4 的 `--continue` 恢复已完成项的逻辑位置，指纹不包含目录。这里持久化导出清单，使用独立任务目录和 `--restart --skip-same`，部分文件重新下载，不承诺字节级续传。暂停和取消不自动销毁原文件。空间不足时检查失败或取消的目录并在停服核对后处理。
- `STAGED` 仅表示已暂存。目标不可用时约每分钟重试，`/flush` 提前重查。只有全部文件的归档回执已写入 SQLite 才会 `COMPLETED`，之后再核对摘要和清理。代理故障会停止下载进程并重新排队，Bot 同时离线；可用 `scripts/admin.sh` 修复。连续失败最多尝试六次。
- 升级前停止服务，完整备份 `data`（含 SQLite 和主账号会话）、暂存、回执、配置及 WebAPI 数据卷。新 tdl 必须先审查 CLI、更新版本和哈希，再通过兼容性测试。不要混用旧 Python 数据库。

## 验证

前三条是开发检查；后两条在已部署、已登录的 Fedora 环境执行，需要 jq、sqlite3。`forward` 要求人工发送超过 20 MiB 的测试文档并输入任务 ID，验证实际归档回执。其他验收见[清单](docs/acceptance.md)。CI 只有推送 `v*` 标签且检查通过后才发布主程序至 GHCR。

```bash
go test ./...
go vet ./...
TDL_TEST_BINARY="$root/tdl/tdl" go test -count=1 -race ./...
bash tests/smoke/live.sh
bash tests/smoke/live.sh forward
```
