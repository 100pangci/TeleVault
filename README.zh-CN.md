# TeleVault

[English](README.md) · [MPL-2.0](LICENSE) · [第三方声明](THIRD_PARTY.md)

TeleVault 是运行在 Linux 上的 Telegram 媒体归档服务。一个非 root 容器提供网页管理、Bot、SQLite 任务队列和安全归档。镜像内置 WebUI 和校验过的官方 [tdl 0.20.4](https://github.com/iyear/tdl/releases/tag/v0.20.4) 独立程序。无需编译、另装下载器、配置宿主机服务或手写 TOML。仅归档你有权保存的内容，暂存不等于备份。

## 快速开始

使用 Linux Docker Compose 或 Rootless Podman 5+。请先阅读[部署教程](docs/deployment.md)，其中包含目录权限、代理密钥和启动命令。支持 `linux/amd64` 与 `linux/arm64`。

- **独立部署**：启动 TeleVault 和独立的 v2rayN WebAPI 8.0.5 容器。只有代理容器有外网出口。
- **已有代理**：只启动 TeleVault，把已有代理接入同一个内部网络。通过网页设置 WebAPI 和 SOCKS5，不要给 TeleVault 添加外网或 host 网络。

把私有数据、暂存、归档父目录分别映射到 `/data`、`/staging`、`/archive`。查看首次启动日志中的初始化令牌，打开 `http://NAS_IP:8086` 创建管理员密码（12–256 个字符），配置代理与管理密钥，登录 Telegram，填写 Bot 令牌、所有者和白名单，设置暂存限制和归档目标，运行自检后启动。

## 存储与升级

| 策略 | 适用场景 |
| --- | --- |
| `direct` | 常驻可写目录。全新安装默认 `media → /archive`。 |
| `mount_auto` | 验证目标子挂载、设备号、文件系统类型及剩余空间后自动归档。 |
| `mount_confirm` | 相同检查通过后，通过 Bot 私聊或网页确认本次清单。拒绝后本次挂载不再提醒。 |

可配置多个目标，新任务使用当前默认目标。动态磁盘请映射**父目录**并开启 `rslave`，例如在宿主机挂载后配置 `/archive/disk`，不能使用 `direct` 代替挂载检测。应用不负责挂载或解锁。见[存储架构、检测基准和安全说明](docs/storage.md)。

**已有用户**：停机备份后复用原数据和暂存目录，保留会话、任务、代理设置和管理员。旧任务不会被自动重定向到新目录。请在网页按原目标名重新绑定实际目录，核对无误后再恢复归档。

## 网页与 Bot 使用

响应式控制台采用 Material 3 Expressive 风格，提供紧凑的实时与累计统计仪表盘、以挂载和归档审批为优先的存储管理、分组导航和跟随系统、浅色、深色主题。见[实际界面截图与设计系统](docs/webui/README.md)。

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
/archive_all
/flush
/status
/node
/node NODE_ID
```

需要确认的挂载按存储目标自动聚合暂存文件，在同一条 Telegram 消息中更新文件名称（超长清单可翻页）。新聊天消息将归档卡片挤到上方时，TeleVault 自动将其移至底部并清理旧卡片。点击「全部归档」仅批准当前清单；确认后，主人聊天中的该批单任务卡片会合并为目标对应的一条置底进度卡片，显示复制字节、已验证文件和已完成任务。所有批准任务完成后，原进度卡片更新为最终完成摘要。主人可通过 `/archive_all` 或 WebUI 下载任务页请求所有待归档任务，并重新开启已暂缓的批次；仍须通过原有挂载确认。

主账号可直接发送或转发文档、视频、音频、照片。主程序不调用 Bot API 下载文件。tdl 导出主账号与 Bot 的消息，核对 Bot 身份、方向、发送秒、说明、类型以及可用的文件名与大小。多条同秒同特征消息可能无法唯一定位，此时拒绝下载，请单独重发或提交原消息链接。不会复用 Bot 消息 ID。相册通过指定消息前后各 10 个 ID 内的同组媒体定位。

## 安全

- 默认局域网端口为 8086；仅本机访问请设置 `TELEVAULT_BIND=127.0.0.1`。不要发布管理接口或 SOCKS 端口。
- 使用域名时，把 `TELEVAULT_UI_HOST` 设置为可信域名（多个用逗号分隔）；反向代理须保留原始 Host，以防 DNS Rebinding。
- 直接提供 HTTPS 时，以只读方式挂载证书和私钥，并同时设置 `TV_TLS_CERT`、`TV_TLS_KEY`；文件必须能被 UID 10001 读取。
- 保持 SELinux Enforcing。挂载使用 `:z`/`:Z` 标签；遇到拒绝时检查 AVC、标签与 UID 映射，不要关闭安全策略。
- 代理保持在内部网络，不要使用 host 网络。
- 不要把凭据放进命令参数、仓库或日志。网页会把 Bot 令牌与代理管理 Key 保存在 `/data`；请保护该目录及其备份。

## 更新与兼容性

- 稳定版 `v*` 发布版本号、`latest` 和 `sha-<完整提交哈希>` 标签；main 发布 `edge` 和 SHA。镜像推送至 GHCR；配置 `DOCKERHUB_USERNAME` 和 `DOCKERHUB_TOKEN` 两个 Actions Secrets 后同时推送 Docker Hub。见[发布设置](docs/deployment.md#release--发布)。
- 上游固定版本：`.github/workflows/upstream.yml` 每周运行。`scripts/upstream.sh --update` 下载最新 tdl，核对官方校验和并运行 CLI 契约测试；校验 v2rayN 压缩包与构建元数据并更新固定版本。工作流随后运行完整测试和真实 WebAPI 集成测试，再创建拉取请求。配置 `UPSTREAM_TOKEN` 密钥、设置仓库变量 `UPSTREAM_AUTO_MERGE=true` 并启用仓库自动合并后，可在检查通过后自动合并。
- 手动升级前停止服务，完整备份 data（数据库、会话、管理设置）、暂存、回执、配置及代理数据卷。审查上游 CLI 与 WebAPI 变更。不要混用旧 Python 数据库。

## 恢复与维护

- `Limit` 和 `Threads` 是 tdl 的文件并发数和单文件线程数。同一命名空间串行执行进程。进度按暂存文件大小采样，可能受预分配、并行写入及重试影响，不是网络流量计。未知总大小时不显示 ETA。
- tdl 0.20.4 的 `--continue` 恢复已完成项的逻辑位置，指纹不包含目录。这里持久化导出清单，使用独立任务目录和 `--restart --skip-same`，部分文件重新下载，不承诺字节级续传。暂停和取消不自动销毁原文件。在任务详情中明确选择失败或取消的任务后，可清理其暂存文件。
- `STAGED` 仅表示已暂存。目标不可用时约每 10 秒重试，`/flush` 提前重查。只有全部文件的归档回执已写入 SQLite 才会 `COMPLETED`，之后再核对摘要和清理。代理故障会停止下载进程并重新排队，Bot 同时离线。
- 升级前停止服务，完整备份 data、暂存、回执、设置及代理数据卷。

## 验证

见[自动化和手动验收](docs/acceptance.md)。

**首次创建管理员：**请输入首次启动日志中的一次性初始化令牌。Secret 文件及
令牌找回方法请参见[部署文档](docs/deployment.md)；请像密码一样保护令牌和日志。

### WebUI 使用统计与系统日志

概览提供累计下载、累计归档容量与文件数量，直接根据 SQLite 中成功暂存的
`files` 记录及验证后持久化的归档回执计算，清理暂存后不减少统计。
统计至多每 30 秒查询一次；数据库中已经不存在的记录不会被估算。

「系统日志」支持级别、模块、时间范围、事件码/英文正文/任务 ID 搜索、
游标分页、实时跟踪、暂停及 JSONL 导出。安全事件保存在数据目录
`/data/logs/`，最多五个 2 MiB 文件，总容量约 10 MiB，重启后保留。
日志使用明确的事件白名单，不转发子进程输出、外部错误文本、订阅地址、
文件名或认证凭据。初始化令牌仅存在于原有受保护的初始化流程及容器日志。
查询与导出均需要管理员会话，并继续遵循 Host 和 CSRF 检查。
无需新增容器、Socket 挂载或运行时。

容量输入支持 B/KiB/MiB/GiB/TiB 精确转换；超出 JavaScript 安全整数范围的
既有值会精确回显，但需要调整至支持的编辑范围后才能通过网页保存。


「关于 TeleVault」显示程序真实版本、源码修订、Go 运行时及平台，可以复制
构建信息，并查看项目链接和本地 WebUI 许可证。无需联网，不改变初始化进度。
