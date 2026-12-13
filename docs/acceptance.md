# Acceptance / 验收

Use a disposable group and credentials. Only the operator mounts and unmounts volumes. Do not disconnect a production disk to test failure handling. Live checks below are not evidence of a test run.

请使用独立测试卷和授权测试媒体。下列脚本不代为解锁、卸载或破坏磁盘。不能把检查步骤本身当成通过记录。

| Command | Scope / 范围 |
| --- | --- |
| `(cd web && npm ci && npm run build)` | Compile the embedded Vue bundle. `go test` and `go build` use `web/dist`; the repository only commits `web/dist/placeholder`. 构建嵌入资源。 |
| `go test ./...` | Platform tests. Linux additionally runs the local agent, restricted socket and an artificial download subprocess. 普通测试不登录 Telegram。 |
| `TDL_TEST_BINARY=/absolute/path/to/tdl go test -count=1 -run TestOfficialCLI ./internal/vault` | Pinned executable version, help and mutually exclusive flags only. 不执行下载。 |
| `bash scripts/ci-webapi.sh` | Linux Docker, throwaway WebAPI with synthetic local subscription and no public networking. 不指向已有节点库。 |
| `podman run --rm -d --network none -p 127.0.0.1:18080:8080 televault:dev` | Zero-config startup: the web interface answers without a config file or proxy. 检查 `/api/session` 返回 `Create:true`。 |
| `bash tests/smoke/live.sh` | Installed Podman service, rootless and SELinux checks, internal network, web endpoint, WebAPI, Telegram over SOCKS, agent response. |
| `bash tests/smoke/live.sh forward` | Owner submits a permitted >20 MiB document; enter job ID. Checks that a large file and receipt are recorded. 需登录真实账号。 |
| `bash tests/smoke/rotation.sh` | Operator supplies numbered volumes and documents; waits for old-volume refusal, successful retry, checks final digest, then requires refusal after the next volume appears. |

## Recovery / 恢复

1. Submit an album and a bounded history job; cancel the confirmation once, then confirm a fresh submission. Check the expected names, sizes and digests against known test files. 验证 `/pause`、`/resume`、`/cancel`；取消不删除文件。
2. In an isolated test deployment, stop the proxy service during transfer. Ensure the download stops and `podman exec televault /usr/bin/televault health` fails. Verify the app has no second network or host route. Start the proxy, wait for the probe, and confirm completed files are reused. 代理中断期间 Bot 也应离线。
3. Restart `televault.service` during transfer and again after staging. Verify no login prompt and only one valid receipt per file. Compare the archived SHA-256 with the test input. 模拟回执落库前后崩溃需在可抛弃的环境中操作。
4. Test read-only or nearly full test destinations and an unexpected mount replacement. Confirm originals survive, no fallback path receives files, and the task is never marked complete prematurely. 生产挂载不可用于故障注入。

## Upstream contracts / 上游契约

- [tdl v0.20.4](https://github.com/iyear/tdl/tree/v0.20.4): `cmd/{root,chat,dl,login}.go`, `pkg/kv/bolt.go`, `app/chat/export.go`, `pkg/tmessage/files.go`, `app/dl/{dl,iter,progress}.go`. The `--continue` key hashes dialog/message IDs and stores finished logical positions. `os.Create` recreates partial output. Never use a shared output directory to infer completion.
- [v2rayN WebAPI 8.0.5](https://github.com/2dust/v2rayN/tree/8.0.5/v2rayN/v2rayN.WebAPI): verify login, profile and subscription response shapes on upgrade. WebAPI health alone does not establish Telegram reachability.
- Recheck [VeraCrypt CLI output](https://github.com/veracrypt/VeraCrypt/blob/master/src/Main/UserInterface.cpp) and kernel mount evidence on the target distribution before production use.
