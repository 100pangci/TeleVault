# 存储 Agent 设计

宿主机的 `storage-agent` 负责把下载器写入暂存区的文件安全归档到已挂载的卷。应用容器只通过受限 Unix Socket 调用，不解析宿主机路径、不接触凭据，也不直接挂载卷。实现位于 `internal/storage`，可执行文件位于 `cmd/storage-agent`。

## 调用契约

```go
type Request struct {
    Task    string
    Backend string
    Name    string
    SHA256  string
    Size    int64
}

func Call(ctx context.Context, socket string, r Request) (string, error)
```

- `Task` 必须是 32 位小写十六进制。
- `Name` 必须是单一文件名：拒绝 `/`、`\`、NUL、`.`、`..`、控制字符、格式字符（含双向覆盖）以及超过 255 字节的名字。
- `Backend` 必须是 `[A-Za-z0-9_-]{1,64}`。
- `SHA256` 必须是 64 位小写十六进制，`Size` 不能为负。

归档请求返回持久回执。`Name` 为空时返回状态字符串：

| 请求 | 返回 |
| --- | --- |
| 纯空请求 | `ready`（存活探针） |
| 仅指定 `Backend` | 可读的后端状态，例如 `backend media: kind=veracrypt volume=7 mount=verified`；卷扫描或挂载核验失败时对应显示 `volume=none` / `mount=failed` |
| `Task` 有值且已有回执 | `archived` |
| `Task` 有值且没有回执 | `unknown` |

状态查询只读：不创建目录、不写探针、不读取或删除暂存文件。主程序拿到回执并持久化后，自行删除暂存文件；Agent 不清理暂存区。

暂存布局固定为：

```text
<staging>/<Task>/<Name>
```

Agent 从暂存区根目录开始，用 `O_NOFOLLOW` 逐级打开任务目录和文件，拒绝符号链接、非普通文件以及大小不符的对象。

## 可视化配置与策略管理

应用侧通过同一受限 Socket 使用以下跨平台 Go 接口。所有类型都带稳定的 JSON 标签，WebUI 可以直接使用 JSON 响应。

```go
func Status(ctx context.Context, socket string) (*StatusReport, error)
func GetPolicy(ctx context.Context, socket string) (*PolicyView, error)
func PreviewPolicy(ctx context.Context, socket string, candidate Policy) (*PolicyPreview, error)
func ApplyPolicy(ctx context.Context, socket string, candidate Policy) (*PolicyPreview, error)

type Policy struct {
    Backends []PolicyBackend `json:"backends"`
}

type PolicyBackend struct {
    ID           string      `json:"id"`
    Kind         BackendKind `json:"kind"`
    ScanDir      string      `json:"scan_dir,omitempty"`
    Pattern      string      `json:"pattern,omitempty"`
    NumberGroup  int         `json:"number_group,omitempty"`
    MountPoint   string      `json:"mount_point"`
    Subdirectory string      `json:"subdirectory"`
    ReserveBytes int64       `json:"reserve_bytes"`
}

type PolicyView struct {
    Staging      string          `json:"staging"`
    StateDir     string          `json:"state_dir"`
    VeraCryptBin string          `json:"veracrypt_bin"`
    Backends     []PolicyBackend `json:"backends"`
    Allowed      []AllowedTarget `json:"allowed"`
}

type AllowedTarget struct {
    Kind       BackendKind `json:"kind"`
    ScanDir    string      `json:"scan_dir,omitempty"`
    MountPoint string      `json:"mount_point"`
}

type PolicyPreview struct {
    Valid        bool          `json:"valid"`
    ArchiveReady bool          `json:"archive_ready"`
    Error        string        `json:"error,omitempty"`
    Status       *StatusReport `json:"status,omitempty"`
}
```

`Status` 返回实时状态：

```go
type StatusReport struct {
    Staging  string          `json:"staging"`
    StateDir string          `json:"state_dir"`
    Backends []BackendStatus `json:"backends"`
}

type BackendStatus struct {
    ID             string            `json:"id"`
    Kind           BackendKind       `json:"kind"`
    ScanDir        string            `json:"scan_dir,omitempty"`
    Pattern        string            `json:"pattern,omitempty"`
    NumberGroup    int               `json:"number_group,omitempty"`
    MountPoint     string            `json:"mount_point"`
    Subdirectory   string            `json:"subdirectory"`
    ReserveBytes   int64             `json:"reserve_bytes"`
    Volumes        []VolumeStatus    `json:"volumes,omitempty"`
    Selected       *VolumeStatus     `json:"selected,omitempty"`
    Mounted        *VolumeStatus     `json:"mounted,omitempty"`
    MountedVolumePath string          `json:"mounted_volume_path,omitempty"`
    Mount          MountStatus       `json:"mount"`
    Destination    DestinationStatus `json:"destination"`
    FreeBytes      uint64            `json:"free_bytes"`
    ArchiveAllowed bool              `json:"archive_allowed"`
    Problem        string            `json:"problem,omitempty"`
}

type VolumeStatus struct {
    Number   int    `json:"number"`
    Name     string `json:"name"`
    Path     string `json:"path"`
    Size     int64  `json:"size"`
    Regular  bool   `json:"regular"`
    Selected bool   `json:"selected"`
    Mounted  bool   `json:"mounted"`
    Problem  string `json:"problem,omitempty"`
}

type MountStatus struct {
    Mounted   bool   `json:"mounted"`
    Verified  bool   `json:"verified"`
    ReadWrite bool   `json:"read_write"`
    ID        uint64 `json:"id,omitempty"`
    Source    string `json:"source,omitempty"`
    FSType    string `json:"fs_type,omitempty"`
    Problem   string `json:"problem,omitempty"`
}

type DestinationStatus struct {
    Exists     bool   `json:"exists"`
    WillCreate bool   `json:"will_create"`
    Writable   bool   `json:"writable"`
    Problem    string `json:"problem,omitempty"`
}
```

状态字段：

- `Volumes` 列出配置的 `scan_dir` 中所有整名匹配 `pattern` 的对象，并给出 `number`、文件名、大小、是否普通文件及问题。非法编号显示为 `-1`。
- `Selected` 是当前最大合法编号卷；存在重复编号、非法编号、非普通文件或无法打开的对象时，`ArchiveAllowed` 为 false，`Problem` 给出原因。
- `Mounted` 是扫描结果中与实际已挂载卷对应的对象；`MountedVolumePath` 显示 VeraCrypt 对配置挂载点报告的实际卷路径，即使它不匹配当前 pattern 或已不在扫描结果中。VeraCrypt 通过 `veracrypt -t --list` 的同一行匹配卷路径、虚拟设备和挂载点；`Mount` 的 `ID`/`Source`/`FSType` 来自 `/proc/self/mountinfo`。
- `Mount.Verified` 表示挂载点唯一、`statx(STATX_MNT_ID)` 与挂载表一致、设备号一致，VeraCrypt 后端还要求卷与挂载的关联证据一致；`Mount.ReadWrite` 单独展示挂载是否可写。
- `Destination.Exists`/`WillCreate` 表示卷内目标目录当前是否存在。状态查询不会创建目录；目录缺失但挂载点可写时显示 `will_create`。
- `FreeBytes` 是目标目录（不存在时为挂载点）的可用空间；`ReserveBytes` 是最低保留空间。
- `ArchiveAllowed` 仅在挂载身份验证通过、挂载可写、目标目录可写且可用空间不少于 `reserve_bytes` 时为 true；实际文件大小仍会在归档请求时再次检查。
- 普通目录（`local`）不要求本身是挂载点，`Mount.Verified` 为 true、`Mounted` 为 false；`mount` 和 `veracrypt` 必须通过真实挂载核验。

策略规则：

- 启动配置中的每个 `(kind, scan_dir, mount_point)` 组合构成预授权白名单，通过 `GetPolicy` 的 `allowed` 返回。WebUI 可以增加、删除、重排 Backend，也可以修改 `id`、`pattern`、`number_group`、`subdirectory`、`reserve_bytes`，但 `kind`、`scan_dir`、`mount_point` 必须命中白名单。
- `staging`、`state_dir`、`veracrypt_bin` 在 Agent 启动后固定，不能通过 Socket 修改；需要修改时停止服务并编辑宿主机配置。
- `PreviewPolicy` 严格解析并校验候选策略，然后按候选策略实际扫描卷、核验挂载并计算可用空间，返回 `Status`。预览不写配置文件、不创建目录、不写探针、不执行挂载或解锁命令。无效策略返回 `valid=false` 和 `error`。
- `ApplyPolicy` 执行同样的校验和实时检查，然后以 `0600` 临时文件、`fsync` 和同目录原子 `rename` 替换宿主机配置文件，最后在进程内切换策略快照。写入失败时旧文件和旧内存策略保持不变；结构有效但卷暂时离线的策略可以保存，此时 `archive_ready=false` 并展示原因。
- 新增预授权目标必须修改宿主机启动配置并重启服务；`ApplyPolicy` 永远不能扩大白名单。
- 策略更新串行化，只对之后开始的请求生效；进行中的归档继续使用开始时的策略快照。

管理操作的 Wire 协议（同一 Socket，一行 JSON）：

| `op` | 请求 | 成功响应 |
| --- | --- | --- |
| `status` | `{"op":"status"}` | `{"ok":true,"status":{...}}` |
| `policy.get` | `{"op":"policy.get"}` | `{"ok":true,"policy":{...}}` |
| `policy.preview` | `{"op":"policy.preview","policy":{"backends":[...]}}` | `{"ok":true,"preview":{...}}` |
| `policy.apply` | `{"op":"policy.apply","policy":{"backends":[...]}}` | `{"ok":true,"preview":{...}}` |

不带 `op` 的请求保持原有归档/状态语义。管理操作如果携带 `task`、`backend`、`name`、`sha256`、`size` 等归档字段会被拒绝。请求上限 64 KiB，响应上限 16 MiB。

## 配置

配置只放在宿主机，格式为 TOML，示例见 `storage-agent/config.example.toml`。TOML 解码复用主程序的 `github.com/pelletier/go-toml/v2`，并禁止未知字段。

```toml
staging = "/srv/televault/staging"
# 可选；默认 <staging 的父目录>/.televault-agent
state_dir = "/srv/televault/agent-state"
# 可选；用于把 VeraCrypt 的虚拟设备映射回卷文件
veracrypt_bin = "/usr/bin/veracrypt"

[[backends]]
id = "media"
kind = "veracrypt"
scan_dir = "/srv/volumes"
pattern = '^volume([0-9]+)\.hc$'
number_group = 1
mount_point = "/mnt/media"
subdirectory = "Telegram"
# 可选：除文件大小外还须保留的字节数
reserve_bytes = 5368709120
```

支持的 `kind`：

- `veracrypt`：每次请求重新扫描 `scan_dir`，按捕获组中的数字选出最大卷，要求该卷正挂载在 `mount_point`。必填 `scan_dir`、`pattern`、`number_group`。
- `mount`：`mount_point` 必须是真实、可写、已挂载的目录。
- `local`：`mount_point` 是受控目录，不要求本身是挂载点；仍使用相同的目录句柄与无覆盖提交协议。

约束：

- 所有路径必须是规范化的 Linux 绝对路径；不接受 `/` 作为根。
- 每个配置最多包含 64 个后端。
- `staging`、`state_dir`、各 `scan_dir`、各 `mount_point` 之间不得相等或互相嵌套。
- `subdirectory` 必须是安全的相对多级路径，归档目标为 `<mount_point>/<subdirectory>/<Name>`。
- `staging` 不能对 group/other 可写；`state_dir` 必须是 Agent 用户所有且权限不向 group/other 开放（通常 `0700`）。
- `pattern` 使用 Go RE2 正则，按整名匹配；捕获组内必须是 1–18 位十进制数字。

每个 `[[backends]]` 同时是 WebUI 策略接口的授权边界。Agent 启动时只接受这些 `kind`、`scan_dir`、`mount_point` 组合；WebUI 可以在这些组合内增删、排序后端并修改 `id`、`pattern`、`number_group`、`subdirectory`、`reserve_bytes`。新增目标必须修改宿主机配置并重启 Agent。

## 轮换卷与真实挂载核验

每个归档请求至少两次获取目标证据：写入临时文件前一次，原子提交前再一次。

1. 打开 `scan_dir`（拒绝符号链接），重新读取目录。
2. 对匹配 `pattern` 的每个名字提取卷号。匹配但卷号非法、同名卷号重复、对象不是普通文件或无法打开，均直接失败，不忽略候选。
3. 选择最大卷号，记录源文件的规范化路径、设备号、inode 和大小。不允许因最新卷不可用而回退到旧卷。
4. 读取 `/proc/self/mountinfo`，要求 `mount_point` 恰好对应一个挂载项（重复挂载视为歧义），挂载选项为 `rw`，且挂载点的 `st_dev` 与挂载项的主/次设备号一致。
5. VeraCrypt 卷要求证明所选卷源文件支撑该挂载。Agent 只读执行 `veracrypt -t --list`（二进制由 `veracrypt_bin` 指定，默认 `/usr/bin/veracrypt`），其每行格式为：
   ```text
   SlotNumber: QuoteSpaces(volume.Path) VirtualDevice QuoteSpaces(volume.MountPoint)
   ```
   必须存在**同一行**同时满足：卷路径等于所选最新卷、虚拟设备等于挂载源、挂载点等于配置的 `mount_point`。不允许把不同卷/不同行的字段拼在一起作为证据。
   - 标准 FUSE 挂载的虚拟设备通常显示为 `veracrypt`；内核方式通常是 `/dev/mapper/veracryptN` 或 `/dev/loopN`，文件系统类型可以是 ext4 等。
   - 未出现在 VeraCrypt 列表中的裸 loop 挂载不会被当作 VeraCrypt，即使其 `backing_file` 恰好是所选卷。
6. 打开目标子目录（逐级 `O_NOFOLLOW`，必要时以 `0750` 创建），检查：
   - 文件系统未只读；
   - 可用空间不少于 `Size + reserve_bytes`；
   - 能创建一个独占的临时探针文件并删除，证明真实可写。
7. 提交前重复扫描卷、读取挂载表并重新打开目标目录。卷号/路径/设备号/inode/大小、mount ID、目标目录的设备和 inode 任何一项变化都中止提交，保留暂存文件。

严格模式意味着：VeraCrypt 列表必须逐行同时匹配卷路径、虚拟设备和挂载点；CLI 不可用、输出无法解析或任一项不一致时拒绝归档。裸 loop 或普通 dm-crypt 映射不会仅因后备文件相同而被接受。

## 安全归档协议

1. 用暂存区目录句柄打开 `<staging>/<Task>/<Name>`，要求普通文件、`O_NOFOLLOW`、大小与请求一致。
2. 在目标目录句柄下以 `O_CREAT|O_EXCL|O_NOFOLLOW` 创建随机临时文件。
3. 边复制边计算 SHA-256；复制字节数必须等于 `Size`，摘要必须等于请求值。任何不一致都删除临时文件并保留暂存原文件。
4. 设置权限、`fsync` 临时文件。
5. 使用 `renameat2(RENAME_NOREPLACE)` 原子提交。文件系统不支持时退回 `linkat` + `unlinkat`，同样保证不覆盖。
6. `fsync` 目标目录。
7. 若目标名已存在：
   - 大小和 SHA-256 一致时视为同一内容的幂等重放，返回已有回执；
   - 内容不一致时返回冲突，绝不覆盖。

最终文件权限为 `0600`；临时文件名带 `.televault-` 前缀，失败时尽力删除。

## 回执与恢复

回执是稳定的单行 JSON，包含版本、任务、后端、文件名、摘要、大小、卷证据（路径、设备号、inode、卷号）、挂载证据（mount ID、挂载点、源、文件系统类型）、目标路径和提交时间。提交时间取最终文件的 mtime，因此同一文件的重放能得到相同回执。

回执原子写入 `state_dir/receipts/`，文件名为 `Task + "-" + SHA-256(Backend + NUL + Name)`（`0600`，目录 `0700`，`RENAME_NOREPLACE`）。回执键是 **Task + Backend + Name**：同一 `Task` 的暂存目录可能包含相册的多个文件，每个文件都有独立回执。

- 只有首份回执生效，后续并发/崩溃重试按同一文件键返回逐字节相同的值。
- 同一 `Task` 下的其他文件名不会与它冲突；同名但摘要或大小不同则返回冲突。
- 已有回执的重放不依赖卷当前是否挂载：归档已落在卷上，应用只需持久化回执后清理暂存。
- 提交成功但回执落盘失败时，重试会对已存在的目标文件做大小和摘要核验，再补写同一回执。

请求按 `Task` 在进程内串行化；跨进程由目录句柄、`O_EXCL` 和 `RENAME_NOREPLACE` 保证不覆盖。

## Socket 与进程边界

服务命令：

```sh
storage-agent -config /etc/televault/storage-agent.toml -socket /run/televault/agent.sock
storage-agent -config /etc/televault/storage-agent.toml -check
storage-agent -status -socket /run/televault/agent.sock
storage-agent -preview candidate.toml -socket /run/televault/agent.sock
storage-agent -apply candidate.toml -socket /run/televault/agent.sock
```

- `-check` 只做离线配置校验，不读取挂载。
- `-status` 通过 Socket 读取运行中的状态；也可用 `-config` 直接检查该配置。
- `-preview` 校验候选策略并做实时卷、挂载与可写性预检，不写入任何文件。
- `-apply` 在候选结构有效且命中预授权白名单后，原子替换策略文件并热加载到运行中的 Agent；实时检查结果随预览返回，卷暂时离线不会阻止保存。`staging`、`state_dir`、`veracrypt_bin` 只能在启动配置中修改。
- 管理操作与归档请求共用同一个受限 Socket，仍然要求 `SO_PEERCRED` 对端 UID 与 Agent 一致。
- Socket 路径必须是规范化的绝对路径，长度小于 108 字节。
- 父目录必须属于 Agent 用户且不能对 group/other 可写；不存在时以 `0700` 创建。
- 仅替换 Agent 用户所有的旧 socket，拒绝覆盖普通文件或符号链接。
- Socket 权限固定为 `0600`，并用 `SO_PEERCRED` 额外要求对端 UID 等于 Agent UID（root 可作为恢复路径）。
- 每条连接只处理一个换行结尾的 JSON 请求；未知字段、尾随数据和超过 64 KiB 的请求均拒绝。
- 并发连接上限 16；请求读取超时 30 秒，响应写入超时 60 秒；归档过程本身不设总超时，由调用方 `context` 控制。

返回给客户端的是稳定错误码，不暴露宿主机路径：`invalid request`、`unknown backend`、`backend unavailable`、`staged file rejected`、`archive conflict`、`archive failed`、`status failed`、`policy failed`。策略校验失败通过 `PolicyPreview{valid:false,error:"..."}` 返回，不作为传输错误。

## 构建与测试

```sh
go test ./internal/storage
GOOS=linux go build -o storage-agent/storage-agent ./cmd/storage-agent
GOOS=linux go test -c ./internal/storage
```

客户端只使用 `context` 与 `net` 的跨平台 API，可在 Windows 编译；服务端实现和挂载核验仅在 Linux 构建。通用测试覆盖请求校验、协议/状态、策略白名单与渲染、TOML、挂载表解析、卷号选择与回执；Linux 测试覆盖本地后端的真实归档、回执重放、冲突不覆盖、符号链接拒绝、卷轮换扫描、实时状态（全部匹配卷、最大卷、挂载失败、空间不足）、策略预览不落盘、未授权路径拒绝、事务式更新与写入失败保留旧策略，以及经 Unix Socket 的端到端调用。

## 已知边界

- 不执行 VeraCrypt 挂载命令；挂载由宿主机管理员或既定单元负责。
- 不删除暂存文件，不修改应用数据库。
- 不支持 Windows 服务端；也没有网络 TCP 监听。
- 归档大文件期间若调用方断开，服务端会继续完成当前提交，以便回执可恢复。
- 状态中的 `ArchiveAllowed` 只代表当前只读检查通过；实际归档仍会在复制前和提交前重新检查卷、挂载、空间与可写性。
- 策略更新不能修改 `staging`、`state_dir`、`veracrypt_bin`，也不能新增预授权目标；这些需要宿主机编辑配置并重启服务。

## 运行条件与安全边界

需要支持 `openat2`、`statx(STATX_MNT_ID)` 的现代 Linux 内核。准备和提交阶段都检查打开目录的挂载 ID，目标子目录不允许跨挂载或符号链接。复制并同步后重新读取临时文件核对 SHA-256。请把配置根目录及其父目录置于可信用户控制之下。禁止在卷挂载期间以同一路径替换容器文件：CLI 报告路径，无法为挂载前发生的同名替换提供历史 inode 证明。文件目录扫描与文件系统提交不属于同一原子操作；有严格换卷时序要求时，先停归档服务再更换卷。策略文件替换要求配置目录和文件由 Agent 用户所有、且不向 group/other 开放写权限。
