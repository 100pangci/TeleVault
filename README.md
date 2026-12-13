# TeleVault

[简体中文](README.zh-CN.md) · [MPL-2.0](LICENSE) · [Third-party notices](THIRD_PARTY.md)

TeleVault archives permitted Telegram media on a Linux NAS. A Go Bot API service owns the SQLite WAL queue. A separate [tdl 0.20.4](https://github.com/iyear/tdl/releases/tag/v0.20.4) process logs into your account, exports messages and downloads files. The app has an internal network only. Both clients use SOCKS5. A host storage agent validates and commits staged files over a restricted Unix socket; the app never sees volume keys or the destination filesystem.

**Development build awaiting live acceptance.** Start with disposable media. Staging is not a backup. Only archive material you may lawfully save. TeleVault does not auto-join groups.

## Fedora Server and rootless Podman

Use Go 1.27.5, Podman 5+, systemd user services, curl, tar and openssl. Run the following from the repository root as the same unprivileged user in one Bash session. Use encrypted storage for data, receipts and staging, and enforce a filesystem quota. The commands assume a new installation.

### 1. Build and configure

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

Set `Owner` in `$cfg/config.toml` to the numeric Telegram ID of the account you will log into. Include it in `Users`. Trust every user on this list: they can request links using your account permissions. The unedited example will not start. Save the BotFather token in `$cfg/secrets/bot` with mode 0600 using a secure editor. Do not put credentials in command arguments, Git or logs.

Edit `$cfg/agent.toml`. Set `staging` and `state_dir` to the expanded absolute host paths for `$root/staging` and `$root/receipts`. TOML does not expand variables. Match `id` to the application `Backend`. For a dry installation, use `kind = "local"`, a dedicated ordinary directory as `mount_point`, and `subdirectory = "Telegram"`; remove `scan_dir`, `pattern` and `number_group`. **Never use local for removable storage.** For VeraCrypt see [storage](docs/storage.md). The example selects the numerically highest capture in `^大好き([0-9]+)\.hc$`, never mtime or lexical order. Mount and unmount manually on the host.

### 2. Choose a proxy topology

Bundled deployment builds a separate local image from the checksum-pinned official [v2rayN WebAPI 8.0.5 prerelease](https://github.com/2dust/v2rayN/releases/tag/8.0.5). Management binds to host loopback only. Do not expose the API or SOCKS ports publicly.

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

Existing instance: skip the bundled build, run `systemctl --user daemon-reload && systemctl --user start vault-network.service`, attach the proxy container to `televault-internal` with alias `v2rayn` and save its management key as `$cfg/secrets/webapi`. For a remote server use a restricted relay on the internal network. Set `Socks` and `WebAPI` to the actual endpoints. Never attach TeleVault to a public or host network. See [proxy notes](docs/proxy.md).

Use the official WebUI to configure nodes, or store an HTTPS subscription URL temporarily in `$cfg/secrets/subscription` (0600). Replace NODE_ID with a returned identifier. Bootstrap on the host: the bot cannot operate without a working proxy.

```bash
bash scripts/admin.sh subscribe /run/secrets/subscription
bash scripts/admin.sh nodes
bash scripts/admin.sh switch NODE_ID
bash scripts/admin.sh health
```

### 3. Sign in and run

```bash
televault-storage -config "$cfg/agent.toml" -check
bash scripts/admin.sh check
bash scripts/login.sh qr                 # or: bash scripts/login.sh code
cp deploy/quadlet/televault.container "$units/"
systemctl --user daemon-reload
systemctl --user start televault.service
journalctl --user -u televault -u televault-storage -n 40
```

Stop `televault.service` before logging in again. Consider `loginctl enable-linger` for unattended operation. Keep SELinux enforcing. For denials inspect AVCs, labels, socket ownership and the effective service UID instead of disabling protections. The proxy and app can restart independently.

## Bot usage

Private chats from allowed users only. Send up to ten links, one per line. History requires confirmation plus either an inclusive ID range (up to 10,000 IDs) or UTC dates (up to 31 calendar days). In `/history` a trailing number identifies a topic. Filters match filename extensions. Only the owner can manage nodes.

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

The logged-in owner can send or forward documents, videos, audio and photos. The service never fetches media via Bot API. tdl exports the owner’s conversation with the bot. Matching checks the bot identity, direction, timestamp, caption, type and available name and size. Ambiguous matches are rejected. Resend separately or submit the original link. Bot API message IDs are not reused as MTProto IDs. Albums use the group ID within ten message IDs either side of the anchor.

## Recovery and maintenance

- `Limit` and `Threads` control tdl parallel files and threads per file. One process at a time owns the namespace. Progress samples file sizes; preallocation, retries and parallel writes can affect estimates. Unknown totals have no ETA.
- In tdl 0.20.4 `--continue` restores logical completed positions and the fingerprint excludes the directory. TeleVault pins a message manifest and uses isolated task directories with `--restart --skip-same`. Partial files restart from scratch. Pause and cancellation retain data. Check failed or cancelled directories offline if space runs low.
- `STAGED` is not final. Unavailable volumes retry about once per minute or via `/flush`. Only persisted receipts for every file allow `COMPLETED`, followed by digest-checked cleanup. Proxy outages interrupt and requeue downloads and disconnect the bot. Use `scripts/admin.sh` to recover. Repeated download errors have a six-attempt limit.
- Before upgrades stop services and back up data (including database and session), staging, receipts, settings and the proxy volume. Review CLI changes and update version and checksums before accepting a new tdl. Do not reuse the former Python database.

## Validation

The last two commands require a live signed-in installation with jq and sqlite3. The forward test prompts for a real document over 20 MiB and a task ID and checks the final receipt. See the [acceptance checklist](docs/acceptance.md). Only successful `v*` tag builds publish the TeleVault image to GHCR.

```bash
go test ./...
go vet ./...
TDL_TEST_BINARY="$root/tdl/tdl" go test -count=1 -race ./...
bash tests/smoke/live.sh
bash tests/smoke/live.sh forward
```
