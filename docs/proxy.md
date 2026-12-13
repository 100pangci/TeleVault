# v2rayN WebAPI 适配与独立部署

本文对应 v2rayN **8.0.5**（上游 tag `8.0.5`，commit
`c564ea0a83ef83833766a1245f1ea771342332bf`）。实现只使用 Go 标准库，新增范围为：

- `internal/proxy/`：WebAPI 客户端、强制走 SOCKS5 的拨号器、Telegram 连通性检查、路由审计及单元/真实环境集成测试。
- `deploy/v2rayn/`：基于**官方 WebAPI release ZIP** 的独立容器封装。
- `docs/proxy.md`：本文。

仓库主镜像不包含 WebAPI；WebAPI 只作为独立的本地镜像构建。

## 1. 部署参数（先看这里）

| 项目 | 值 |
| --- | --- |
| 镜像名 | `localhost/televault-v2rayn:8.0.5` |
| WebAPI | 容器内 `5080/tcp`，`http://<host>:5080` |
| 代理入口 | 容器内 `10808/tcp` 与 `10808/udp`，mixed HTTP/SOCKS |
| 持久目录 | `/data`（容器 UID/GID `10001:10001`） |
| 凭据 | Management Key 原始文本文件；推荐 Podman secret 挂载到 `/run/secrets/v2rayn_web_api_key` |
| 关键环境变量 | `V2RAYN_WEB_API_KEY_FILE` 或 `V2RAYN_WEB_API_KEY`、`V2RAYN_DATA_HOME=/data`、`V2RAYN_WEB_PROXY_PORT=10808`、`V2RAYN_WEB_PROXY_LISTEN_ALL=true`、`V2RAYN_WEB_AUTOSTART=false` |

安全边界：

- `5080` 是管理面，必须要求 Management Key。上游在容器/非回环监听时强制该 Key；
  不要把 `5080` 发布到公网。默认 compose 只绑定 `127.0.0.1`。
- `10808` 是数据面代理入口。只有需要外联的代理容器应能访问它。
- 不要禁用上游的监听地址、Management Key 或 CORS 策略来“方便访问”。
- 本项目的 Go 客户端是原生 HTTP 客户端，不发送浏览器 `Origin`，不需要配置
  `V2RAYN_WEB_ALLOWED_ORIGINS`。

## 2. 上游接口核对

客户端严格按 8.0.5 源码中的路由与响应封装实现：

| 客户端方法 | 上游请求 | 行为 |
| --- | --- | --- |
| `Health(ctx)` | `GET /api/health` | 公共端点，要求 HTTP 200 且 `{"status":"ok"}`；不登录，不证明节点可用。 |
| `Status(ctx)` | `GET /api/status` | 返回 Core 运行状态、持久化选择、实际运行节点、监听端口和 WebAPI build identity。 |
| `Version(ctx)` | `GET /api/status` | 返回 `data.webVersion`；若该字段为空，再尝试读取本机健康响应中的版本 header。 |
| 登录/续期 | `POST /api/auth/login`，body `{"key":"<Management Key>"}` | 返回 `data.token`；之后所有受保护请求发送 `Authorization: Bearer <token>`。 |
| `Nodes(ctx)` | `GET /api/profiles?subscriptionId=` | 空 `subscriptionId` 在源码中等价于全部分组；返回响应 `data` 原始 JSON 数组。 |
| `Current(ctx)` | `GET /api/status` | 取 `data.currentProfileId`。这是持久化选择，不表示该节点已运行。 |
| `Switch(ctx,id)` | `POST /api/profiles/{id}/select` | 请求 v2rayN 选择并启动/重启 Core；成功后仍需用 `Status`/`Check` 验证实际运行节点。 |
| `Subscribe(ctx,url)` | 见下 | 创建或复用订阅、触发异步更新、等待完成并校验节点。 |
| `AuditRouting(ctx)` | `GET /api/settings/routing-profiles`、`.../{id}/rules`、`/api/settings/core-templates` | 审查活动路由的最终出口、Telegram 规则及可能替换路由的自定义 Core 配置。 |
| `Check(ctx,socksURL)` | 健康、状态、路由 API + SOCKS5 `CONNECT api.telegram.org:443` | 组合验证 WebAPI、Core 当前节点、活动路由审计和 Telegram TCP 可达性。 |


订阅流程（与 `Services/V2rayRuntime.cs`、`WebApiEndpoints.cs` 对齐）：

1. `GET /api/subscriptions`，按**完整 URL 精确匹配**复用已有订阅。
2. 不存在则 `POST /api/subscriptions`，body 含
   `remarks`、`url`、`enabled:true`、`type:"subscription"`；上游生成 ID。
   存在则 `PUT /api/subscriptions/{id}`，同样显式标记为 subscription 并启用。
   `remarks` 只取 URL 的 host，避免把订阅链接中的访问令牌写入 v2rayN 数据。
3. `POST /api/subscriptions/{id}/update?useProxy=false`，上游返回 HTTP 202，
   后台执行下载/解析。
4. 轮询 `GET /api/operations`，直到该订阅 ID（或全局更新的空字符串 ID）消失。
   若遇到 `subscription_update_busy`，先等待冲突操作结束再重试。
5. `GET /api/profiles?subscriptionId={id}` 校验至少存在一个 profile；否则返回
   `ErrNoNodes`。上游即使导入 0 个节点也会更新时间戳，因此不能用时间戳判断成功。

说明与限制：

- 订阅更新是上游后台任务；客户端以“操作消失 + 至少一个节点”判定成功。
  若已有旧节点但本次远端刷新失败，旧节点仍会让校验通过；需要严格“本次一定成功”
  时应结合 SSE `subscription-progress` 或日志，本客户端未使用 SSE。
- `Subscribe` 会启用被复用的订阅（`enabled:true`），这是有意行为。
- `Subscribe` 在调用方 context 无更早 deadline 时最多等待 5 分钟。
- 失败不会自动删除新订阅或回滚已有订阅；重试是幂等的（URL 匹配后复用）。

## 3. Go 包约定

```go
import (
    "context"
    "time"

    "github.com/go-telegram/bot"
    "televault/internal/proxy"
)

client := proxy.New("http://127.0.0.1:5080", string(secretFileContents))
if err := client.Health(ctx); err != nil { /* WebAPI 进程不可用 */ }

status, err := client.Status(ctx)   // runningProfileId 与 currentProfileId 分别表示实际/持久化节点
version, err := client.Version(ctx) // WebAPI build version
nodesJSON, err := client.Nodes(ctx) // 原始 JSON 数组，元素含 indexId/remarks/isCurrent 等
err = client.Switch(ctx, "profile-id")
err = client.Subscribe(ctx, subscriptionURL)

audit, err := client.AuditRouting(ctx) // 活动路由表；Unsafe() 表示发现直连/其他节点出口
err = client.Check(ctx, "socks5://v2rayn:10808") // 检查路由并经 SOCKS5 连 api.telegram.org:443

tgHTTP, err := proxy.NewHTTPClient("socks5://v2rayn:10808", 30*time.Second)
if err == nil {
    b, err := bot.New(token, bot.WithHTTPClient(30*time.Second, tgHTTP))
    _ = b
    _ = err
}
```

### 3.1 `secret` 格式

`New(baseURL, secret string)` 的 `secret` 是凭据文件的**内容**，支持两种格式：

1. **原始 Management Key 文本**（推荐，容器与 Go 客户端共用同一文件）：
   ```
   <12-4096 个字符的 V2RAYN_WEB_API_KEY>
   ```
   允许一个结尾换行；首尾空白会被裁剪。
2. **JSON**（便于密钥管理器生成）：
   ```json
   {"apiKey": "..."}
   ```
   也接受 `"api_key"` 或 `"key"` 字段。值同样裁剪首尾空白。

注意：容器入口只接受原始 key 文本，不会解析 JSON。容器和客户端共用凭据时请使用原始文本。

### 3.2 方法语义

- `Health` 只检查公共 `/api/health`，不验证 Management Key，也不证明 Core、所选节点或 Telegram 可达。
- `Status` 读取 `coreRunning`、`runtimeState`、`currentProfileId`、`runningProfileId`、监听器和 `webVersion`；持久化选择与实际运行节点可能不同。
- `Version` 优先读取认证后的 `data.webVersion`。健康响应版本 header 只在上游判定为本机诊断请求时提供，不能依赖远程部署总会返回。
- `Switch` 返回代表上游接受并完成选择操作，不替代 SOCKS/Telegram 连通性检查。切换后应调用 `Check`。
- `AuditRouting` 检查活动 routing profile 的最终出口和匹配 Telegram 域名/IP/端口的规则。`direct` 会列入 `Direct`，命名节点出口会列入 `Alternate`，`block` 会列入 `Blocked`。
- `Check` 在 Core 运行且实际节点等于持久化所选节点后，执行路由审计，再经指定 SOCKS5 listener 对 `api.telegram.org:443` 发起 TCP CONNECT。若 WebAPI 报告了 `configuredProxyPort`（否则用 `runningProxyPort`），`socksURL` 的端口必须与之一致，否则返回 `ErrSOCKSListenerMismatch`，避免探测与实际 Telegram 流量走到别的代理。它不会发送 Bot API 请求或替调用方配置 HTTP/tdl 代理。
- `AuditRouting` 的 `Warnings` 表示无法本地判定安全性（未知 geosite/geoip 类别、进程规则、无法读取的 profile、启用的全量 Core 配置模板）；`Check` 对这些情况以 `ErrRoutingAuditIncomplete` 失败关闭。`Notes` 只记录未匹配节点的 outbound tag 会回退到 proxy，属于提示，不影响检查结果。命中 `block` 的规则不会产生直连泄漏，但会使 Telegram 不可达，最终由 SOCKS5 探测失败发现。
- `NewDialer` 的 `DialContext` 可作为 `http.Transport.DialContext`；`NewHTTPClient` 不配置直连回退。Telegram Bot API 客户端使用这个 HTTP client，tdl 命令继续显式传 `--proxy socks5://...`。
- 所有方法都受调用方 `context.Context` 控制；WebAPI 的 `http.Client` 不额外设置总超时。
- 登录 token 在进程内缓存；收到 401 时会清空并重新登录一次。
- `Nodes` 返回上游 `data` 原样 JSON 字符串，不是 `{success,...}` 信封。
- 非成功响应返回 `*proxy.Error`，其中包含 HTTP 状态、`Code`、`MessageKey`；订阅无节点返回 `proxy.ErrNoNodes`（可 `errors.Is`）。
- `Client` 可并发使用；`Subscribe` 在单个客户端内串行化。

## 4. 独立容器

### 4.1 使用官方 release 二进制

`deploy/v2rayn/Containerfile` **不执行 `dotnet publish`**，直接下载官方
`2dust/v2rayN` 8.0.5 release 的完整 WebAPI ZIP，并强制校验 SHA-256：

| RID | 资产 | SHA-256 |
| --- | --- | --- |
| linux-x64 | `v2rayN-linux-64-WebAPI.zip` | `ade1b6db7afed95ad3ce61c058db4f3669e9baaa6434fe7d051237cd5ad49c20` |
| linux-arm64 | `v2rayN-linux-arm64-WebAPI.zip` | `0093d7b8b52e3c954cda781a7a1b03fda0451309b07089af23914ee032ec64f9` |

ZIP 解压后为扁平目录（无顶层文件夹）：`v2rayN.WebAPI`、
`v2rayN.WebAPI.build.json`、`.env.example`、`bin/xray/xray`、
`bin/sing_box/sing-box`、`bin/mihomo/mihomo`、Geo 数据等。构建时逐一检查这些文件。

### 4.2 构建

```sh
docker build -f deploy/v2rayn/Containerfile \
  --build-arg RID=linux-x64 \
  -t localhost/televault-v2rayn:8.0.5 \
  deploy/v2rayn
```

Podman 使用相同参数（`podman build ...`）。ARM64 NAS 将 `RID` 改为
`linux-arm64`。

### 4.3 Compose

```sh
cp deploy/v2rayn/.env.example deploy/v2rayn/.env
# 编辑 .env：V2RAYN_WEB_API_KEY_FILE 指向宿主机上的原始 key 文件
docker compose --env-file deploy/v2rayn/.env \
  -f deploy/v2rayn/compose.yaml up -d --build
```

Compose 将 key 作为 secret 挂载到 `/run/secrets/v2rayn_web_api_key`，并把
`v2rayn-data` 命名卷挂到 `/data`。默认只发布到宿主机回环：

- `127.0.0.1:5080` → 管理 API
- `127.0.0.1:10808`（TCP/UDP）→ 代理

### 4.4 Podman 直接运行

```sh
printf '%s' "$(cat /secure/path/v2rayn.key)" | podman secret create v2rayn_web_api_key -
podman volume create televault-v2rayn-data

podman run -d --name televault-v2rayn --restart=unless-stopped \
  -p 127.0.0.1:5080:5080/tcp \
  -p 127.0.0.1:10808:10808/tcp -p 127.0.0.1:10808:10808/udp \
  -v televault-v2rayn-data:/data:Z,U \
  --secret v2rayn_web_api_key,type=mount \
  -e V2RAYN_WEB_API_KEY_FILE=/run/secrets/v2rayn_web_api_key \
  localhost/televault-v2rayn:8.0.5
```

`:U` 让 Podman 把卷属主调整为容器用户 `10001`。若使用 bind mount，必须自行
`chown 10001:10001`，否则入口脚本无法创建数据目录和 Core 链接。

Quadlet 可复用这些约定：镜像 `localhost/televault-v2rayn:8.0.5`、
`PublishPort=127.0.0.1:5080:5080/tcp`、`PublishPort=127.0.0.1:10808:10808/tcp`、
`PublishPort=127.0.0.1:10808:10808/udp`、`Volume=televault-v2rayn-data:/data:Z,U`、
`Secret=v2rayn_web_api_key,type=mount`、`Environment=V2RAYN_WEB_API_KEY_FILE=/run/secrets/v2rayn_web_api_key`。
仓库中的 `deploy/quadlet/v2rayn.container` 同时接入内部网络 `vault.network`
（`televault-internal`）和出站网络 `vault-out.network`（`televault-egress`）；主程序默认以
`socks5://v2rayn:10808`、`http://v2rayn:5080` 连接，可在网页中修改。

### 4.5 环境变量

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `ASPNETCORE_URLS` | `http://0.0.0.0:5080` | 容器内监听；非回环必须有 Key。 |
| `V2RAYN_WEB_API_KEY` | 空 | Management Key，12–4096 字符。 |
| `V2RAYN_WEB_API_KEY_FILE` | `/run/secrets/v2rayn_web_api_key` | 原始 key 文件；仅当 `V2RAYN_WEB_API_KEY` 为空时读取。 |
| `V2RAYN_DATA_HOME` | `/data` | 配置、SQLite、WebAPI 状态与日志根目录。 |
| `V2RAYN_WEB_PROXY_PORT` | `10808` | mixed 入站端口。 |
| `V2RAYN_WEB_PROXY_LISTEN_ALL` | `true` | 允许容器内其他地址连接代理端口。 |
| `V2RAYN_WEB_AUTOSTART` | `false` | 由主程序调用 `Switch`，不自动拉起 Core。 |
| `DOTNET_BUNDLE_EXTRACT_BASE_DIR` | `/data/.net-bundle` | 单文件运行时解压目录。 |

`V2RAYN_DATA_HOME` 的路径细节：上游 `Program.cs` 设置
`XDG_DATA_HOME=<V2RAYN_DATA_HOME>` 与 `V2RAYN_LOCAL_APPLICATION_DATA_V2=1`，
因此 `Utils.StartupPath()` 变成 `<V2RAYN_DATA_HOME>/v2rayN`，Core 期望位于
`<V2RAYN_DATA_HOME>/v2rayN/bin`。官方 ZIP 的 Core 在 `/app/bin`，入口脚本会创建
`/data/v2rayN/bin -> /app/bin` 符号链接；这修复了直接使用上游 Containerfile 时
Core 查找路径与数据目录不一致的问题。

### 4.6 验证

```sh
curl -fsS http://127.0.0.1:5080/api/health
# {"status":"ok"}
```

回环请求的响应头还包含 `X-v2rayn-Webapi-Version: 8.0.5` 与 Core 状态。日志：

```sh
docker logs -f televault-v2rayn
# 或 podman logs -f televault-v2rayn
```

容器内 Management Key 无效/缺失时入口脚本会直接退出；WebAPI 自身也会拒绝
容器环境中的无 Key 启动。

## 5. 主程序职责

本包为代理数据面提供强制 SOCKS5 拨号与 Telegram 连通检查；主程序仍负责选择节点、在健康检查失败时暂停/恢复下载、订阅定时刷新和重试策略。

推荐主程序流程：

1. `Health` 等待 WebAPI 就绪；用 `Version` 确认上游版本。
2. 需要导入节点时调用 `Subscribe`；`Nodes` 取得候选节点后由操作者/调用方决定选择，再调用 `Switch`。
3. 调用 `Check(ctx, socksURL)`；`socksURL` 必须是 v2rayN Core 的本地监听地址。只有 WebAPI、Core 当前节点、活动路由审计、监听端口一致性和 Telegram SOCKS TCP 探测全部通过，才标记代理可用。
4. Bot API 使用 `NewHTTPClient(socksURL, timeout)` 建立 HTTP 客户端，且 `socksURL` 必须与 `Check` 传入的完全相同；所有 tdl 命令都显式传 `--proxy socks5://...`。不得给 Telegram 客户端配置未代理的备用 transport。
5. 定期重跑 `Check`；失败时暂停/中断下载，恢复后重新验证再继续。`Current` 单独使用不能证明 Core 存活。

## 6. 测试记录

测试环境与结果（本次交付）：

- Go 工具链 1.27.5（模块声明 `go 1.27.5`，未修改 `go.mod`）。
- `go test ./internal/proxy -count=1`：通过。
- `go vet ./internal/proxy`：通过。
- 单元测试使用本地 fake WebAPI 与 fake SOCKS5，覆盖登录/订阅/切换、活动路由审计（安全、直连、其他节点、未知类别、启用的 Core 模板）、`Check`（Core 未运行、节点不一致、监听端口不一致、未知路由、SOCKS5 拒绝/探测成功）以及 SOCKS5 认证和 `NewHTTPClient` 强制代理。
- 官方 Windows 8.0.5 WebAPI release（SHA-256
  `79df60ce04ac6eec2a47227dbda03fd44a9c559e1c191904817a1e2d3f089a06`）
  真实运行集成测试：`Health`、登录、`Nodes`、`Subscribe`（首次创建、同 URL
  复用、空订阅返回 `ErrNoNodes`）、`Current`、`Switch` 全部通过；另验证了在选中
  订阅分组后 `Nodes` 仍返回全部分组（空 `subscriptionId`），以及 `Switch`
  不存在的 ID 返回 HTTP 409 / `profile_not_found`。`/api/health` 回报
  `X-v2rayn-Webapi-Version: 8.0.5`，`Switch` 后 Core 状态为 `running`，
  Xray 26.11.9 在独立端口 `127.0.0.1:15084` 监听。
- 官方 Linux x64 与 arm64 ZIP 已下载并核对 SHA-256、ZIP 目录、文件权限和
  x64 ELF 头；x64 的 `v2rayN.WebAPI.build.json` 为
  `{"version":"8.0.5","commit":"c564ea0a83ef83833766a1245f1ea771342332bf","rid":"linux-x64"}`。
- 当前环境没有 Docker/Podman，因此未实际执行容器构建/启动；Containerfile 的
  下载、校验、解压、文件检查步骤与已验证的官方 ZIP 一致。

复现集成测试：

```sh
export TELEVAULT_V2RAYN_API_URL=http://127.0.0.1:5080
export TELEVAULT_V2RAYN_API_KEY="$(cat /secure/path/v2rayn.key)"
# 需要 Core 二进制时再设置 TELEVAULT_V2RAYN_TEST_SWITCH=1
go test ./internal/proxy -run TestIntegrationRealV2rayN -count=1 -v
```
