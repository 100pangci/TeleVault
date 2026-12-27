# Acceptance / 验收

Use disposable directories and permitted test media. This checklist describes **how to test**, not what has passed. Never unplug a production disk to simulate a failure. / 使用独立测试目录和授权媒体。以下是执行步骤，不代表已通过，勿在生产盘上模拟故障。

## Automated checks / 自动化检查

```sh
(cd web && npm ci && npm run build && npx playwright install chromium && npm test)
go mod verify
go vet ./...
go test -count=1 ./...
# Linux runners with a C compiler:
go test -race -count=1 ./...
bash tests/archive-linux.sh
bash scripts/ci-webapi.sh
docker build -f Containerfile -t televault:check .
bash tests/smoke/container.sh televault:check
# Disposable Docker host, no existing TeleVault resources:
bash tests/smoke/compose.sh all
# Rootless Podman with a shared parent and permission to mount a test tmpfs:
docker save televault:check | podman load
bash tests/smoke/podman.sh televault:check
```

- Playwright drives administrator creation, the queue, code/QR login prompts, mobile layouts, translations, proxy response filtering and archive decisions. Storage tests seed SQLite and replace the probe, not the action handler. 浏览器测试使用真实管理接口与数据库，不连接真实 Telegram。
- The Go suite includes migration, persisted refusal and approval, stale mount and manifest checks, insufficient space, owner-only callbacks, and on Linux the direct archive engine and an artificial download subprocess. 普通测试不需要账号。
- `tests/archive-linux.sh` compiles a test-only image without a shell or external route. It uses a real tmpfs and a loopback Bot endpoint, checks that no target file exists before confirmation, then verifies a two-file commit and cleanup. An additional copy-time detach test runs in a private `unshare` namespace where allowed. A printed `SKIP` is not a pass. 测试不要求业务容器具有任何挂载权限。
- `TDL_TEST_BINARY=/absolute/path/to/tdl go test -count=1 -run TestOfficialCLI ./internal/vault` checks the [tdl 0.20.4-televault.4](https://github.com/100pangci/tdl/tree/v0.20.4-televault.4) CLI contract. `scripts/ci-webapi.sh` checks [v2rayN WebAPI 8.0.6](https://github.com/2dust/v2rayN) with a synthetic subscription, verifies the running build identity and checks that the Core and proxy listener recover after changing an active subscription endpoint. Neither is a live Telegram download.
- Build both Linux platforms using Buildx and check the published manifest before release. Validate the [deployment examples](deployment.md) on a fresh machine, without existing volumes, configuration or external executables. 发布前核对两个架构的清单和镜像内许可证、对应源码与可执行文件。

## Archive and staging regression checks / 归档与暂存回归

After the web build and Chromium installation above, run these checks from the repository root. / 完成上面的前端构建和 Chromium 安装后，在仓库根目录执行以下检查。

```sh
go test -count=1 -run 'Test(StageClear|CancelledRun|TaskRefusal|OwnerTaskRefusal|ArchiveDelivery|ArchiveUndo|WebApprovalUndo|TelegramUndo|ClosedWebApproval|WebRenderCanRescue|UndoBeforeWeb)' ./internal/vault
(cd web && npm test -- storage.spec.ts)
```

- Verify refusal survives bulk retry and restart. Confirm the owner cannot refuse another user's task through the Bot. / 拒绝单项后重试与重启仍应跳过。主账号通过 Bot 只能拒绝自己的任务。
- Check the shared undo deadline, failed delivery and late task cards. / 检查隐藏按钮、网页提前关闭、两端送达超时和取消后迟到的任务卡片。
- Confirm only the original preview once. Validate changed files, active transfers and approved runs remain untouched. / 同一预览只能在原入口确认一次。确认后检查预览期间变动的文件、传输中任务和已批准批次均保留。

## Live checks / 实机验收

1. Run `bash tests/smoke/live.sh` against the rootless Podman installation with SELinux enforcing. Verify the only application network is internal. Stop the proxy in a disposable deployment: Bot and downloads must go offline, without a direct fallback. Restore the proxy and verify the queue resumes. 验证代理中断时不会直连。
2. Mount a disposable disk under the propagated parent **after** container startup. Compare `findmnt` with the WebUI. Choose `mount_confirm`, stage a file, decline, restart and verify no duplicate prompt. Retry explicitly, unmount and remount, then exercise the old button; it must not write. Confirm only the fresh prompt. 在宿主机和容器分别核对设备、文件系统及可用空间。
3. Try a read-only or nearly full destination, and a mismatched baseline. Verify the underlying directory stays empty, staging survives, and no completion receipt is issued. Inspect the SHA-256 of archived files and check restart recovery with both pending and completed tasks. 核对 SQLite 中的回执与文件摘要。
4. With a signed-in owner and `sqlite3` installed, run `bash tests/smoke/live.sh forward` and follow the prompt for a permitted document over 20 MiB. Test an album, a bounded history job, pause/resume and cancellation. 不提交会话、令牌、下载记录或测试媒体。
