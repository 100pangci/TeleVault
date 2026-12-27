# TeleVault

<a name="project-top"></a>

<p align="center"><img src=".github/readme-banner.svg" width="100%" alt="Self-hosted / Telegram — From chat to archive"></p>

<p align="center"><a href="README.md">English</a> · <strong>简体中文</strong></p>

<p align="center"><a href="#guide-1">快速开始</a> &nbsp; · &nbsp; <a href="#guide-2">存储与归档审批</a> &nbsp; · &nbsp; <a href="#guide-5">安全</a></p>

[部署教程](docs/deployment.md) · [存储架构](docs/storage.md) · [WebUI 截图](docs/webui/README.md) · [MPL-2.0](LICENSE) · [第三方声明](THIRD_PARTY.md)

TeleVault 是面向 Linux NAS 的 Telegram 媒体归档服务。你可以私聊 Bot 发送消息链接，以主账号直接转发文件，或在 WebUI 粘贴链接。TeleVault 先下载到暂存区，再把文件写入归档目标，校验 SHA-256 并记录回执，最后清理暂存副本。

**归档盘不必一直挂载。** 例如，VeraCrypt 卷锁定时，先把文件下载到 SSD。等你在宿主机上解锁并挂载卷后，再通过 Telegram 或 WebUI 核对清单、批准整批归档。对于常驻磁盘，也可以直接自动归档。

请只归档你有权保存的内容。TeleVault 使用已登录账号的访问权限，跳过受保护的消息，不负责解锁卷。暂存不等于备份。

![TeleVault 中文概览，展示下载、存储和连接状态，使用示例数据](docs/webui/overview-zh-CN.webp)

<a name="guide-1"></a>

## 快速开始

需要 Linux（`amd64` 或 `arm64`）、Docker Compose v2 或 Rootless Podman 5+、一个 Telegram 用户账号、一个通过 [BotFather](https://t.me/BotFather) 创建的 Bot，以及可用的代理节点或订阅。TeleVault 需要同时访问 **v2rayN WebAPI 和 SOCKS5**，只有 SOCKS 端口不够。

[主镜像](Containerfile)包含 Go 服务、内嵌 Vue WebUI、SQLite 队列和经过校验的临时安全修复版 [tdl 0.20.4-televault.4](https://github.com/100pangci/tdl/releases/tag/v0.20.4-televault.4) 独立程序。[v2rayN WebAPI 8.0.6](deploy/v2rayn/Containerfile) 单独运行。通过网页配置时，无需编译、在宿主机安装 tdl 或手写 TOML。

### 全新部署：Docker Compose

[独立部署示例](deploy/compose/compose.yaml)默认使用命名卷。如果要把文件存进 NAS 上的指定目录，或使用按需挂载的磁盘，请在**首次启动前**先看[宿主机目录与动态挂载](#宿主机目录与动态挂载)。已有实例请直接看[更新与兼容性](#更新与兼容性)。

模板默认引用 GHCR 的 `:latest` 和 `:8.0.6`，它们是**发布版本的标签**，推送到 `main` 不会生成这两个标签。以下示例明确使用 Docker Hub 上的 [TeleVault](https://hub.docker.com/r/ywpc05/televault/tags) 和 [v2rayN](https://hub.docker.com/r/ywpc05/televault-v2rayn/tags) 主分支构建。

```sh
git clone https://github.com/100pangci/TeleVault.git
cd TeleVault/deploy/compose

# 仅首次执行：生成私有管理密钥，不打印密钥，不覆盖已有 .env。
(
  set -eC
  umask 077
  key=$(openssl rand -hex 32)
  printf '%s\n' \
    'TELEVAULT_IMAGE=docker.io/ywpc05/televault:edge' \
    'V2RAYN_IMAGE=docker.io/ywpc05/televault-v2rayn:edge' \
    "V2RAYN_WEB_API_KEY=$key" > .env
)
```

请妥善保管 `.env`，稍后需要在网页填写同一个管理密钥。默认监听 **`0.0.0.0:8086`**。如果只允许本机访问，在启动前向 `.env` 加入 `TELEVAULT_BIND=127.0.0.1`；如果 8086 已占用，可设置 `TELEVAULT_PORT=8090`。更多选项见 [Compose 配置示例](deploy/compose/.env.example)。

```sh
# 在 deploy/compose 目录执行，适用于独立部署、命名卷模式
docker compose --env-file .env -f compose.yaml up -d
docker compose --env-file .env -f compose.yaml ps
```

| Compose 服务 | 职责 | 网络与存储 |
| --- | --- | --- |
| `televault` | `serve`：WebUI、Bot、任务队列、tdl 与归档 | 只接入 `televault-internal`，不发布端口。根文件系统只读，数据、暂存、归档卷可写。 |
| `ui-forward` | 复用主镜像，执行 `ui-forward` | 接入入站网络和内部网络，只将宿主机发布的端口转发到 `televault:8080`。不挂载应用数据，根文件系统只读。 |
| `v2rayn` | 独立代理和管理接口 | 接入内部网络和出站网络，使用独立的 `/data` 持久卷；根文件系统未设为只读。5080 和 10808 不发布到宿主机。 |

**已有 v2rayN？** 改用[已有代理版 Compose](deploy/compose/compose.existing-proxy.yaml)，仍会启动 `televault` 和 `ui-forward` 两个服务。按[部署教程](docs/deployment.md)创建内部网络，将已有代理以别名 `v2rayn` 接入，同时保留代理原有的出站网络。此模式只需用 `TELEVAULT_IMAGE` 指定主镜像版本。

**Rootless Podman：** [Quadlet 方案](docs/deployment.md#rootless-podman-quadlet)使用用户级 systemd 和 Podman 端口转发，不启动 `ui-forward`。[安装脚本](scripts/install-quadlet.sh)支持用 `--image` 指定主镜像、`--archive` 指定专用归档父目录、`--with-proxy` 一并安装代理。若使用 `edge` 并安装了配套代理，还需把已安装的 `v2rayn.container` 中的镜像改为 `Image=docker.io/ywpc05/televault-v2rayn:edge`，启动前执行 `systemctl --user daemon-reload`。Compose 的 `.env` 不作用于 Quadlet。

### 首次登录与试归档

1. 在私密终端用 `docker compose --env-file .env -f compose.yaml logs televault` 或 Quadlet 的用户日志查看自动生成的**一次性初始化令牌**。初始化完成前，它也保存在 `/data/setup-token`。打开 `http://NAS_IP:8086`（如改过端口请替换），创建 12–256 个字符的管理员密码。初始化令牌、代理管理密钥和 Bot Token 是三种不同的凭据。详见[令牌找回与 Secret 文件配置](docs/deployment.md#administrator-setup-token)。
2. **连接 v2rayN**：保存 `http://v2rayn:5080`、`socks5://v2rayn:10808` 和代理管理密钥。导入订阅或加载已有节点，选择节点并测试。刷新订阅不等于启动节点。TeleVault 会将已启用的订阅设为由 v2rayN 每日自动刷新，接入已有实例时也会调整该周期。
3. **登录 Telegram**：扫码或使用手机号登录，按提示填写验证码和两步验证密码。用 BotFather 提供的令牌「保存并检测身份」。在「授权用户」中点击「检测主账号」。Owner ID 必须是当前登录用户的数字 ID，不是 Bot ID，且必须在授权列表内。授权用户提交的链接会使用主账号的访问权限下载，请只添加可信用户。
4. **暂存空间与存储目标**：设置容量限制和默认目标。全新数据库默认使用 `media` → `direct` → `/archive`。若不是常驻磁盘，请在**提交任何任务之前**改为挂载策略。
5. 运行「环境检查」，再到「服务管理」点击「启动 Bot 和下载调度器」。私聊 Bot 发送 `/start`，再发一条有权保存的小文件链接；也可以在「下载任务」页面提交一条链接。使用 `mount_confirm` 时，等卷就绪后批准清单。确认任务变为 `COMPLETED`，并在目标目录核对实档，不能只看下载进度达到 100%。

<a name="guide-2"></a>

## 存储与归档审批

| 策略 | 何时写盘 |
| --- | --- |
| `direct` | 直接写入 `/archive` 或其下的常驻可写目录，**不会**等待磁盘挂载。 |
| `mount_auto` | 目标本身是已验证的可写子挂载点，设备号、文件系统类型均匹配且空间充足时自动写入。 |
| `mount_confirm` | 在上述检查通过、空间足以容纳整批文件并保留 `MinFree` 后，还需主账号在 Bot 私聊中批准，或由已登录的 WebUI 管理员批准。 |

任务记录的是**目标名**。切换默认目标只影响新任务。删除目标会让原任务继续等待；修改同名目标的路径会改变尚未归档文件的去向。批次已有部分文件落盘时，请先核对再改路径。

### 宿主机目录与动态挂载

使用[宿主机目录覆盖文件](deploy/compose/compose.host.yaml)时，每次执行 Compose 都要同时指定主文件和覆盖文件。例如，在 `deploy/compose` 下执行 `docker compose --env-file .env -f compose.yaml -f compose.host.yaml up -d`。启动前按[目录权限说明](docs/deployment.md#docker-compose)创建专用可写目录，并在 `.env` 设置以下三项：

| 宿主机路径变量 | 容器路径 | 用途 |
| --- | --- | --- |
| `TELEVAULT_DATA_HOST` | `/data` | 私有本地数据：SQLite、管理员与代理设置、Bot 凭据、Telegram 会话、任务清单、回执和事件。 |
| `TELEVAULT_STAGING_HOST` | `/staging` | 按任务 ID 隔离的下载暂存区。与数据目录、归档目录分开。 |
| `TELEVAULT_ARCHIVE_HOST` | `/archive` | 常驻归档目录，或动态挂载点的**父目录**。容器的访问范围是映射进来的整棵目录树，不只是网页配置的目标。 |

以移动盘或加密卷为例：

1. 设置 `TELEVAULT_ARCHIVE_HOST=/srv/vault`，使用专用父目录。覆盖文件通过 `rslave` 接收宿主机挂载事件。**不要直接绑定动态挂载点**，否则在宿主机卸载后，容器仍可能保留旧文件系统的引用。
2. 在宿主机解锁并挂载到 `/srv/vault/disk`。检查父目录的挂载传播方式和实际挂载点，不要把未挂载时的空目录作为检测基准：

   ```sh
   findmnt -T /srv/vault -o TARGET,PROPAGATION
   findmnt -M /srv/vault/disk -o TARGET,MAJ:MIN,FSTYPE,OPTIONS
   ```

3. 在「存储目标」中填写容器路径 `/archive/disk`，选择 `mount_auto` 或 `mount_confirm`，填入已挂载时的 `MAJ:MIN` 和 `FSTYPE`，对照「挂载状态」核验。普通目录或同文件系统的绑定挂载不能通过验证。设备号会变化，也可能被复用，尤其是 device-mapper 设备；修改检测基准前先在宿主机核实卷的身份。

挂载策略允许在卷离线时启动调度器。文件会留在暂存区，TeleVault 不会回退到挂载点下方的普通目录。详见 [Linux 挂载传播与检测](docs/storage.md)。

### 批准范围与落盘规则

- **请求不等于批准**：`/archive_all` 或「下载任务」页的「全部归档」会调度已暂存、等待中的任务，重新开启已暂缓的批次，**不会跳过审批**。Bot 向主账号按目标汇总清单，文件多时可翻页。在该确认卡片或网页对应请求上批准，只对本次挂载和当前清单有效。挂载身份变化或新增文件后需要重新批准。暂缓后本次挂载不再提醒，除非主动重试或重新挂载。
- **单独拒绝**：在「下载任务」中展开已暂存或暂缓的任务，选择「拒绝归档」。自动重试、重新挂载和「全部归档」都会跳过它。需要恢复时，单独点击「立即归档」。已批准的任务改用批次操作。
- **撤销批准**：`mount_confirm` 的撤销窗口只有一次。Telegram 确认进度卡发送或编辑成功，或前台 WebUI 报告撤销按钮已渲染且可见，先就绪的一端启动 5 秒倒计时。等待送达期间也能撤销。若两端在批准后 30 秒内都未就绪，系统自动撤销，保留暂存。
- **取消本次归档**：倒计时结束后，在 Telegram 进度卡或网页存储页操作。只暂停该批次尚未完成的任务。已经落盘的文件和回执保留，后续新下载不受影响。取消的任务退出默认列表，可在等待存储筛选中单独恢复，或从存储页重试该批次。详见[确认与恢复](docs/storage.md#confirmation-and-recovery--确认与恢复)。
- **进度**：有新聊天消息时，Bot 会将实时卡片移至底部并回收旧操作按钮。批准后，主账号的任务卡片按目标合并为一条进度消息，显示已复制字节、已验证文件和已完成任务。完成或取消时，进度卡更新为对应的最终状态。
- **路径**：`/staging/<task-id>/12345_678_clip.mp4` 会归档到 `/archive/disk/12345_678_clip.mp4`，目标下**不再套任务 ID 目录**。暂存文件名由 tdl 的对话 ID、消息 ID 和处理后的文件名组成。同名同内容经校验可复用；同名不同内容保留原文件，新文件使用类似 `12345_678_clip (<task-id>).mp4` 的名称。
- **完成条件**：校验 SHA-256，以不覆盖已有文件的方式写入，把实际落盘路径写进 `/data/receipts/` 下的回执。任务中每个文件的回执都已记入 SQLite 后，任务才变为 `COMPLETED`。清理暂存副本前再次核对摘要。

## Bot 使用与命令速查

只接受**授权用户私聊**。一次最多发送 10 条消息链接，每行一条。以下是独立示例，请替换为你自己的频道、话题和消息 ID。

```text
https://t.me/channel_name/123
https://t.me/c/123456789/42/567
/album https://t.me/channel_name/123
/history https://t.me/channel_name 100 200 mp4,mkv
/history https://t.me/c/123456789/42 2026-01-01 2026-01-03 jpg
```

- `/album` 在指定消息前后各 10 个消息 ID 内查找同组媒体。`/history` 接受频道、群组或话题链接，范围按消息 ID（最多 10,000 个 ID）或 UTC 日期（最多 31 个日历日）指定，**均包含首尾**。最后可加逗号分隔的扩展名。历史命令中，链接末尾数字表示**话题 ID**。历史下载确认与后续归档审批是两次不同操作。
- 已登录的主账号还可直接发送或转发文档、视频、动画、音频、语音、视频留言和照片。tdl 从主账号与 Bot 的会话中，根据 Bot 身份、消息方向、发送时间、说明和可用的媒体信息匹配消息。不用 Bot API 下载文件，也不把 Bot API 消息 ID 当作 MTProto ID。无法唯一匹配时，请单独重发或提交原消息链接。

| 命令 | 作用 |
| --- | --- |
| `/start`、`/help`、`/settings`、`/language zh-hans` | 查看帮助、语言设置或切换语言。也可用 `/lang`，支持 `zh-hant` 和 `en`。 |
| `/queue`、`/tasks FAILED,PAUSED`、`/task TASK_ID` | 列出自己的任务、按状态筛选或查看指定任务。 |
| `/confirm TASK_ID` | 确认处于 `CONFIRM` 的历史下载任务，**不是**批准归档。 |
| `/pause TASK_ID`、`/resume TASK_ID`、`/cancel TASK_ID` | 暂停、恢复或取消下载。暂停和取消不会删除暂存数据。 |
| `/retry TASK_ID`、`/clean TASK_ID [TASK_ID...]` | 重试失败或取消的任务，或明确删除所选失败、取消任务的暂存文件。 |
| `/status`、`/storage`、`/flush` | 查看代理和暂存状态、检查存储目标，或提前重查等待中的任务。 |
| `/archive TASK_ID`、`/archive_all` | 请求归档单项任务；**仅主账号**可请求处理所有符合条件的暂存任务，跳过已取消和已拒绝的任务。 |
| `/refuse TASK_ID` | 主账号可拒绝自己的单项归档并保留暂存。用 `/archive TASK_ID` 重新请求归档。 |
| `/clean_all` | 主账号预览所有用户的空闲暂存，覆盖所有分页和筛选。两分钟内在原入口确认才会永久删除。也可在 `/storage` 或网页「下载任务」中操作。 |
| `/node`、`/node NODE_ID` | **仅主账号**：列出节点，或切换节点并重新检查代理。 |

## 日常使用与排查

[响应式 WebUI](docs/webui/README.md) 支持简体中文、繁体中文、英文，以及跟随系统、浅色和深色主题。「关于 TeleVault」可离线查看实际运行版本、源码修订、平台、Go 运行时和内嵌许可声明。

| 现象 | 排查方法 |
| --- | --- |
| WebUI 正常，Bot 无响应 | 开始手机号或扫码登录、退出本地会话、停止服务都会停用 Bot 和调度器。取消登录不会自动恢复。核对账号和授权列表，重跑环境检查并启动服务，在「系统日志」查看 `proxy_online` 和 `bot_ready`。 |
| `proxy_offline` | 在网页核对 WebAPI 管理密钥、实际运行节点、路由和 SOCKS 端口。TeleVault 通过 SOCKS5 验证 Telegram 连通性。检查失败会中断下载并重新排队，不会回退直连。详见[代理说明](docs/proxy.md)。 |
| 再发相同链接却返回旧任务 | 同一用户向同名目标提交相同请求时，会复用已有任务，即使任务已完成。失败和取消的任务不参与去重。 |
| `RETRY_WAIT` 或暂存空间不足 | 默认暂存上限 50 GiB、预留 5 GiB，`Limit=2` 表示同时下载两个文件，`Threads=4` 表示每个文件使用四线程。已知总大小超过上限的任务会失败，临时空间不足则等待重试。 |
| `STAGED` 或 `WAITING_FOR_VOLUME` | 检查目标名、挂载、设备号、文件系统、权限和剩余空间。原因码 `confirm` 表示「等待确认归档」，`declined` 表示「已暂缓归档」。等待中的任务约 10 秒后重试。`/flush` 只提前重查，不能代替批准。 |
| 重启后进度变化 | 同一命名空间一次只有一个 tdl 进程。任务复用已保存的清单，以 `--restart --skip-same` 重新执行，未完成的文件从头下载，不保证字节级续传。速度按文件大小采样，不是网络流量；总大小未知时不显示 ETA。 |

**容量输入**支持 B、KiB、MiB、GiB、TiB 之间的精确换算。超出 JavaScript 安全整数范围的已有值会精确显示，但需要调低到可编辑范围内才能通过网页保存。

**可选 CLI**：`televault -config PATH check` 只验证 TOML 配置文件，不检查运行中的服务。请先复制 [config.example.toml](config.example.toml)，在私有副本中填写 `Owner`、`Users`。`health`、`nodes`、`switch NODE_ID` 使用该配置及其指定的代理凭据文件，不会自动读取网页的 `/data/management.json`。仅通过网页部署时，直接使用「环境检查」即可。

「概览」按 SQLite 保留的暂存文件记录和已验证回执统计累计下载、归档数量与容量，包括已清理的记录，缓存 30 秒。「系统日志」支持筛选、搜索、实时跟踪和 JSONL 导出，在 `/data/logs/` 下最多保留 5 个 2 MiB 的文件，不记录子进程原始输出、文件名、订阅链接或凭据。容器启动日志与此分开，可能包含初始化令牌。

<a name="guide-5"></a>

## 安全

- 不要将 WebUI 直接暴露到公网。默认允许 IP 地址和 `localhost`。使用域名时，在 `TELEVAULT_UI_HOST`（Compose）或 `TV_HOST`（Quadlet）中填写可信域名，多个域名用逗号分隔。反向代理需保留原始 `Host`。直接提供 HTTPS 时，只读挂载证书和私钥，并在主容器设置 `TV_TLS_CERT`、`TV_TLS_KEY`。
- 主应用只接入内部网络。不要使用 host 网络，也不要发布代理端口。保护好 `.env`、`/data`、代理数据和相应备份，不要提交凭据或把启动日志贴到公开 issue。
- 标准 Docker 绑定目录需允许 UID/GID `10001:10001` 写入。Rootless Podman Compose 设置 `TELEVAULT_USERNS_MODE=keep-id:uid=10001,gid=10001`。如果 Compose 实现无法以正确属主挂载来自环境变量的 Secret，可改用 Quadlet。
- 保持 SELinux Enforcing。宿主机目录覆盖文件及 Quadlet 中的 `:Z`/`:z` 用于**专用目录**。绝不要对 `/mnt`、家目录或无关磁盘递归重打标签。分别检查 UID 映射、父目录的路径搜索权限和新挂载文件系统的标签，不要授予容器挂载权限。

## 更新与兼容性

1. 停止写入，备份数据目录（含会话和回执）、暂存区、归档、配置及代理卷。沿用原有路径、属主、命名空间、`.env` 和 Compose 文件组合。**不要执行 `down -v`。**
2. 若使用上面的独立部署命名卷示例，在 `deploy/compose` 下执行以下命令。使用宿主机目录时，**每条命令**都要在主文件后追加 `-f compose.host.yaml`。主服务和转发服务一起重建，避免转发服务仍运行旧镜像。

   ```sh
   docker compose --env-file .env -f compose.yaml pull
   docker compose --env-file .env -f compose.yaml up -d --force-recreate
   ```

3. 在「关于」核对运行版本，检查服务状态和存储目标。旧队列若缺少目标，请按原目标名重新绑定后再恢复写入。旧版嵌套目录的回执仍然有效，历史归档不会自动搬迁。不要混用旧 Python 数据库。详见[迁移说明](docs/storage.md#upgrade--升级)。

[镜像发布工作流](.github/workflows/ci.yml)推送到 GHCR，也可同步到 Docker Hub。`main` 为两个镜像发布 `edge` 和 `sha-<TeleVault 完整提交哈希>`。推送 `v*` 标签时，主镜像使用项目版本，代理镜像使用上游版本；稳定版还会发布 `latest`。需要精确复现时请固定已核实的镜像摘要。代理镜像的 OCI revision 指向 **v2rayN**，不是 TeleVault。详见[发布设置](docs/deployment.md#release--发布)。

## 验证

[自动化检查与实机验收](docs/acceptance.md)涵盖 Go、Playwright、Compose、Linux 真实挂载及代理集成测试。请使用一次性测试目录，不要在生产 NAS 上模拟故障。[每周上游工作流](.github/workflows/upstream.yml)使用 [`scripts/upstream.sh --update`](scripts/upstream.sh) 验证上游版本变更，通过检查后提出更新。自动合并还需启用仓库自动合并、设置 `UPSTREAM_AUTO_MERGE=true` 和具备相应权限的 `UPSTREAM_TOKEN`。

---

<p align="center"><a href="https://github.com/100pangci">100pangci</a> &nbsp; · &nbsp; <a href="#project-top">↑ TeleVault</a></p>
