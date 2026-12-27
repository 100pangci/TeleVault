# Storage architecture / 存储架构

TeleVault owns the queue, staged media, and archive transaction. It never mounts, unlocks, formats or ejects a disk. Only expose dedicated directories. The application can read and write **all** files exposed under `/archive`; do not bind the host root, a home directory or a tree containing secrets.

主程序在同一进程内管理队列、暂存、归档和回执。宿主机只负责挂载和解锁。映射给 `/archive` 的整个目录树都在应用的读写边界内，请使用独立目录，不要映射宿主机根目录、家目录或凭据目录。

| Container path / 容器路径 | Purpose / 用途 |
| --- | --- |
| `/data` | Private local filesystem for Telegram session, settings, admin login, SQLite WAL and `receipts/`。需持久化且仅应用用户可访问，不建议使用网络盘存放 SQLite。 |
| `/staging` | Isolated downloads by task ID. 暂存区与归档、数据目录分开，不要将同一目录映射两次。 |
| `/archive` | Deployment boundary. Map a permanent directory here; mount removable filesystems **under** it. 部署者授权的目录树；动态磁盘必须挂在其子目录。 |

## Targets / 存储目标

A target name is a stable queue key (`[A-Za-z0-9_-]{1,64}`). The selected default applies to **new** jobs. Removing a target leaves its jobs waiting; restoring the same name resumes them. Changing the path for an existing name redirects outstanding files, so reconcile any partially committed batch before doing that. `MinFree` is the number of bytes to leave free after writing.

目标名是任务的持久化路由键。切换默认目标只影响新任务。删除目标不会删除暂存；重新配置同名目标后继续。修改同名目标的路径会重定向未完成文件，请先核对部分完成的批次。最低剩余空间按字节计算。

| Strategy | Behaviour / 行为 |
| --- | --- |
| `direct` | Immediately archive to an existing writable directory. **Only for permanent storage**; it does not wait for a disk. 仅用于固定目录，不能用作移动盘自动检测。 |
| `mount_auto` | Wait for a matching writable submount, then write automatically. 等待目标子挂载身份匹配且可写。 |
| `mount_confirm` | Same checks plus a persistent owner or WebUI decision. 额外要求 Bot 所有者或网页管理员明确批准。 |

## Linux propagation / 挂载传播

Example: bind `/srv/vault` to `/archive` with `rslave`, mount the disk on the host at `/srv/vault/disk`, then select `/archive/disk`. **Do not bind the disk directory itself** as the propagation root: that bind may pin the old filesystem after a host unmount. On Linux, check both the parent propagation and the mounted filesystem:

```sh
findmnt -T /srv/vault -o TARGET,PROPAGATION
findmnt -M /srv/vault/disk -o TARGET,MAJ:MIN,FSTYPE,OPTIONS
```

The host source must receive mount events (typically `shared`). Docker Compose uses `bind.propagation: rslave` on a bind volume; Podman uses `-v /srv/vault:/archive:rslave`. Named volumes and Docker Desktop VM file sharing are not substitutes. If the rootless runtime or host namespace filters mount events, configure the host's mount propagation or restart the container after mounting. Never grant the container mount privileges. Make the filesystem writable by the mapped UID and give both the parent and newly mounted filesystem suitable SELinux labels. Do not recursively relabel unrelated data.

示例：把常驻父目录 `/srv/vault` 以 `rslave` 映射到 `/archive`，宿主机挂载点为 `/srv/vault/disk`，网页目标填 `/archive/disk`。不要直接绑定动态挂载点，否则卸载后可能仍固定旧文件系统。上面两条命令分别核对父目录传播方式、实际挂载设备号和类型。将 **已挂载时** 的 `MAJ:MIN` 和 `FSTYPE` 填入网页。检查容器内观测值，不能拿未挂载的底层目录作基准。Rootless 模式仍要求宿主机传递挂载事件；若无法传播，挂载后重建容器并重新核对。保持 SELinux Enforcing，给父目录及新挂载文件系统分别设置适当标签和映射 UID 的访问权限。

The engine compares `/proc/self/mountinfo`, `statx`, the opened directory's device and filesystem metadata, write access and available capacity. A directory existing is not evidence that a disk is mounted. A mount instance is distinct from a device number. Device numbers can change or be reused; they are **not a cryptographic disk identity**. Review the baseline after hardware changes. Where disk provenance matters, verify the media on the host and use `mount_confirm`.

检测失败时保留暂存，不会回退到父目录。设备号可能被重用，不能作为物理磁盘唯一标识；换盘后要重新核对基准。对来源敏感的介质，请在宿主机确认后使用 `mount_confirm`。

## Confirmation and recovery / 确认与恢复

1. A completed download records task ID, filename, length and SHA-256. Only unreceipted files in staged, waiting or archiving jobs enter the ordered per-target manifest. 已下载文件进入按目标排序的清单。
2. The service checks the entire batch plus the reserve. An opaque, single-use request ID binds a decision to a mount identity and manifest digest. Only the owner in a private Bot chat or an authenticated WebUI administrator can approve. The Bot shows the destination, count, size and free space. 在存储目标页暂缓整个请求后，本次挂载保持静默，可从网页重试或由所有者再次触发归档；这只会重新询问，不会代替批准。
3. SQLite records notification state before sending. A crash in that narrow interval can leave a pending request visible only in the WebUI. Remounts or manifest changes invalidate earlier approvals; each successful receipt removes exactly one file from the approved manifest in the same SQL transaction. 重启不重发已记录的提示，挂载变化及清单变化需重新确认。
4. A directory handle pins the target. The engine copies to a temporary file, verifies SHA-256, synchronizes data, checks mount identity and commits without replacing existing files. New files are placed directly in `<target>/<filename>` without a task-ID subdirectory. Identical existing files can be reused after digest verification; a different regular file with the same name is preserved, and the new file receives a stable task-specific suffix before its extension. Receipts record the actual destination. 文件直接写入目标目录；同名同内容可复用，同名不同内容自动添加任务标识后缀，绝不覆盖。文件和目录同步后才持久化回执。
5. The worker marks the job complete only when all file receipts have been recorded. Cleanup checks the staged digest again. If storage is unavailable or a write fails, leave staging in place. Disk-full or disconnected network filesystems may block kernel I/O; no application can guarantee a deadline for such calls. 暂存上限与最低剩余空间分别控制下载和归档；网络文件系统必须支持可靠同步和无覆盖原子提交，否则保持等待。

### Refusing a single task / 单独拒绝归档

To exclude a task before approval, expand it on the **Tasks** page and choose **Refuse archive** next to **Archive now**. The task keeps its staged files and stays excluded across restarts, remounts, batch retries and **Archive all**. Select **Archive now** on that task to restore eligibility. The owner can also use `/refuse TASK_ID` and `/archive TASK_ID` on their own Telegram tasks. An already approved batch uses the undo and cancel controls below.

在「下载任务」展开未批准的任务，点击「立即归档」旁边的「拒绝归档」。已暂缓归档的任务也可单独拒绝。暂存文件会保留，重启、重新挂载、批次重试和「全部归档」都会跳过该任务。单独点击「立即归档」即可恢复，仍按原有挂载策略申请批准。Telegram 主人也可在自己的任务卡上操作。已经批准的批次使用下方的撤销或取消功能。

### Cancelling an approved archive / 取消已批准的归档

Every `mount_confirm` approval offers **Undo approval** in both Telegram and the WebUI. The first successful delivery starts one five-second window. Telegram delivery means the Bot API accepted a new or edited progress card. WebUI delivery means the Storage page reported the rendered button in view in a visible tab. Closing the page leaves Telegram available. Phone notifications can arrive later than Telegram’s acknowledgement.

If neither interface is ready within 30 seconds of approval, TeleVault automatically revokes the approval and keeps the unfinished batch staged for retry. New downloads can request approval separately. You can undo during delivery or during the countdown. Neither deadline resets on restart, refresh or duplicate delivery. Upgrading from a version with unbounded waits gives pending deliveries one 30-second period. Direct and automatic targets have no delay.

批准 `mount_confirm` 归档后，Telegram 和 WebUI 都会提供「撤销批准」。Telegram 的 Bot API 确认进度卡发送或编辑成功，或前台网页报告撤销按钮已渲染且可见，哪边先就绪就从那一刻开始计时 5 秒。直接关闭网页后，Telegram 仍可启动计时。手机收到通知可能晚于 Bot API 确认。

批准后 30 秒内两端均未就绪，系统会自动撤销批准，保留该批次未完成的暂存文件，之后可以重试。同一目标的新下载仍可单独申请批准。等待送达和倒计时期间均可撤销，无需二次确认。重启、刷新和重复通知不会重置截止时间。升级时，旧版仍在无限等待的批准会获得一次 30 秒的送达期限。直接写入和自动挂载策略不增加等待。

Use **Cancel archive batch** on the Telegram progress card or in WebUI Archive requests. Only unfinished jobs in that approved batch are held across remounts and restarts. Other jobs and new downloads on the same target remain eligible for their own confirmation. An in-flight copy stops cooperatively. A file already at atomic commit may remain at its destination. Verified receipts and staging for unfinished jobs are retained. Once the last receipt is recorded, the batch finishes normally.

To restore a cancelled job, use the waiting filter in Tasks or retry a specific batch in Storage. `/archive_all` skips cancelled and refused jobs. A confirmation-required target still needs a fresh approval. When upgrading from target-wide cancellation, only outstanding members of the last cancelled run for each held target stay on hold.

在 Telegram 进度卡或网页归档请求中点击「取消本次归档」，仅暂停该批次仍有未归档文件的任务。重启或重新挂载后仍保留暂停状态。同一目标的其他任务和新下载文件照常申请确认。正在复制的文件将在安全检查点停止，已经原子提交的文件可能保留在目标目录。未完成任务的暂存文件和已有回执均保留。最后一份回执写入后，批次正常完成。

取消后，剩余任务退出默认列表。可在任务页筛选等待存储的任务并单独恢复，或在存储页重试指定批次。`/archive_all` 会跳过已取消和已拒绝的任务。需要确认的目标仍须重新批准。升级时，原先暂停整个目标的记录会转换为仅暂停该目标最近一次取消批次中未完成的任务。

## Upgrade / 升级

Stop writers, back up the entire data and staging trees, existing archive, receipts and proxy volume. Reuse `/data` and `/staging` without changing the namespace, paths or ownership. Existing `admin.json`, `management.json`, Telegram sessions and task rows stay in place. The database gains an auxiliary confirmation table and a target list. **Only new databases** start with `media → direct /archive`. For an old queue, map each former target name explicitly in the WebUI before writes resume. Existing SQLite and on-disk receipts for the previous task-ID layout remain valid; existing archives are not moved automatically. Reconcile files committed externally but not reflected in SQLite before resuming; no external configuration or receipt directory is silently imported.

升级前停止写入并完整备份数据、暂存、历史归档、回执和代理卷。保留会话命名空间、目录映射和属主。旧数据库不猜测目标位置，须在网页重新绑定原目标名；历史 SQLite 及磁盘回执保留；已经归档的任务目录不会自动移动。对旧系统已写盘但还没登记到数据库的文件，请先人工核对。不要同时运行新旧写入进程。

## Clear staging / 清空暂存

Use **Clear all staging** in WebUI Tasks or the owner's Telegram `/storage` menu (shortcut `/clean_all`). The preview covers all users and pages. Confirm within two minutes to permanently remove the listed idle staging files, including held or refused jobs and files waiting for archive approval. A history request still in `CONFIRM` has yet to be released for download and is excluded. Active transfers and approved batches are skipped. Completed archives retain their receipts and use the existing verified staging cleanup. Changed files, links and untracked directories are excluded. Submit the source again to download a discarded file.

在网页「下载任务」或 Telegram 主账号的 `/storage` 中点「清空全部暂存」，也可发 `/clean_all`。预览覆盖所有用户和分页。两分钟内确认后永久删除预览中的空闲暂存文件，包括已取消、已拒绝和等待归档确认的任务。尚未确认下载的历史请求（`CONFIRM`）不参与清理。跳过正在传输、已批准、预览后发生变化的任务，以及符号链接和未知目录。已归档文件及回执保留，已完成任务的暂存仍由原有校验流程清理。清空后如需重新下载，请重新提交链接。

Each interface keeps one preview. Opening another preview in the same interface replaces the first. Confirm or cancel in the original interface. Either action consumes the preview. After expiry or a service restart, preview again. The final counts reflect what was actually removed.

网页和 Telegram 各保留一份预览。同一入口重新预览会使上一份失效，确认和取消都会消耗这份预览。请在原入口操作，超时或服务重启后重新预览。确认时会复查任务和文件，最终清理数量以结果提示为准。
