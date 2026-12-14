# TeleVault

[简体中文](README.zh-CN.md) · [MPL-2.0](LICENSE) · [Third-party notices](THIRD_PARTY.md)

TeleVault archives permitted Telegram media on Linux. A non-root container serves the embedded WebUI, runs the Bot and SQLite queue, and commits verified downloads. It includes the checksum-pinned official [tdl 0.20.4](https://github.com/iyear/tdl/releases/tag/v0.20.4) as a separate CLI. No host service, compilation, external downloader or application TOML is required. Only archive material you may lawfully save. Staging is not a backup.

## Quick start

Use Docker Compose or rootless Podman 5+ on Linux (`amd64` or `arm64`). Follow the [deployment guide](docs/deployment.md) for directory permissions, proxy credentials and exact startup commands.

- **Standalone:** run TeleVault and the independent v2rayN WebAPI 8.0.5 container. Only the proxy has an egress network.
- **Existing proxy:** run TeleVault alone and attach the existing proxy to its internal network. Enter the WebAPI and SOCKS5 endpoints in the browser. Do not add host networking or an Internet route to TeleVault.

Map private data, staging and the archive parent to `/data`, `/staging` and `/archive`. Read the setup token from the first-start logs, open `http://NAS_IP:8086` and create the administrator password (12–256 characters). Set up the proxy and management key, sign into Telegram, configure the Bot token, owner and allowlist, choose staging limits and archive targets, run the checks and start the service.

## Storage and upgrades

| Strategy | Behaviour |
| --- | --- |
| `direct` | Permanent writable directory. Fresh installations default to `media → /archive`. |
| `mount_auto` | Wait for a verified submount, matching device and filesystem type, and sufficient space. |
| `mount_confirm` | Same checks plus the owner's private Bot approval or a WebUI decision. A refusal silences this mount cycle. |

Define multiple targets and select the default for new jobs. For removable disks map the **parent** with `rslave`, mount the disk on the host and configure e.g. `/archive/disk`. Never use `direct` for a directory that must wait for a disk. TeleVault neither mounts nor unlocks volumes. See [storage architecture, baselines and safety](docs/storage.md).

**Upgrades:** stop and back up the old installation, then reuse its data and staging paths. Sessions, tasks, proxy settings and administrator credentials remain in place. Old jobs are not redirected automatically. Explicitly map their original target names in the WebUI before resuming writes.

## Web interface and bot usage

The responsive console uses Material 3 Expressive-inspired styling, a compact live and lifetime dashboard, operation-first storage management, grouped navigation, and system/light/dark themes. See the [actual WebUI screenshots and design system](docs/webui/README.md).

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
/archive_all
/flush
/status
/node
/node NODE_ID
```

For confirmation-required targets, staged files are grouped by target into one live Telegram message with paginated names. When new chat messages bury the card, TeleVault moves it to the bottom while retiring the old message. **Archive all** approves only the currently listed batch. After approval, the owner’s task cards are consolidated into a single bottom progress card for the target, showing copy bytes, verified files and completed tasks. The card becomes a permanent completion summary only when every approved task is complete. The owner command `/archive_all` (also available from Tasks in the WebUI) requests archiving for every staged/waiting job and reopens deferred batches; it does not bypass mount confirmation.

The logged-in owner can send or forward documents, videos, audio and photos. The service never fetches media via Bot API. tdl exports the owner's conversation with the bot. Matching checks the bot identity, direction, timestamp, caption, type and available name and size. Ambiguous matches are rejected. Resend separately or submit the original link. Bot API message IDs are not reused as MTProto IDs. Albums use the group ID within ten message IDs either side of the anchor.

## Security

- The UI defaults to LAN port 8086. For local-only access set `TELEVAULT_BIND=127.0.0.1`. Never publish the management API or SOCKS ports.
- For DNS names, set `TELEVAULT_UI_HOST` to a comma-separated list of trusted names; preserve the original Host at the reverse proxy. This protects against DNS rebinding.
- To serve HTTPS directly, mount the certificate and key read-only and set `TV_TLS_CERT` and `TV_TLS_KEY`; both files must be readable by UID 10001.
- Keep SELinux enforcing. Use `:z`/`:Z` labels on mounts and inspect AVCs, labels and UID mapping instead of disabling protections.
- Keep the proxy on the internal network. Do not add host networking.
- Keep credentials out of command arguments, Git and logs. The web interface stores the bot token and proxy management key under `/data`; protect that directory and its backups.

## Updates and compatibility

- Stable `v*` releases publish version, `latest` and `sha-<full commit>` tags to GHCR and, when `DOCKERHUB_USERNAME` and `DOCKERHUB_TOKEN` are configured as Actions secrets, Docker Hub. Main builds use `edge` and SHA tags. See [release configuration](docs/deployment.md#release--发布).
- Upstream pins: `.github/workflows/upstream.yml` runs weekly. `scripts/upstream.sh --update` downloads the latest tdl release, verifies the published checksums, runs the signed-off CLI contract, verifies the v2rayN bundle and build metadata, and updates the pins. The workflow then runs the full test suite and the real WebAPI integration test before opening a pull request. Provide an `UPSTREAM_TOKEN` secret, set `UPSTREAM_AUTO_MERGE=true` as a repository variable and enable repository auto-merge to merge automatically after checks pass.
- Before a manual upgrade, stop services and back up data (database, session, management settings), staging, receipts, configuration and the proxy volume. Review upstream CLI and WebAPI changes. Do not reuse a former Python database.

## Recovery and maintenance

- `Limit` and `Threads` control tdl parallel files and threads per file. One process at a time owns the namespace. Progress samples file sizes; preallocation, retries and parallel writes can affect estimates. Unknown totals have no ETA.
- In tdl 0.20.4, `--continue` restores logical completed positions and the fingerprint excludes the directory. TeleVault pins a message manifest and uses isolated task directories with `--restart --skip-same`. Partial files restart from scratch. Pause and cancellation retain data. Use the task details to clean staging for a selected failed or cancelled task.
- `STAGED` is not final. Unavailable volumes retry after about ten seconds or via `/flush`. Only persisted receipts for every file allow `COMPLETED`, followed by digest-checked cleanup. Proxy outages interrupt and requeue downloads and disconnect the bot.
- Before upgrades, stop services and back up data, staging, receipts, settings and the proxy volume.

## Validation

See [automated and live acceptance checks](docs/acceptance.md).

**First-time administrator:** enter the one-time setup token shown in the first
startup logs when creating the administrator. See the setup-token section in
[deployment](docs/deployment.md) for secret-file and recovery instructions.
Protect the token and logs as credentials.

### WebUI observability

The overview shows lifetime downloaded and archived bytes and file counts. These
are derived from committed `files` rows and verified archive receipts, including
cleaned historical files, rather than network traffic. Totals refresh at most
every 30 seconds; data that predates retained database records cannot be recovered.

The **System logs** page offers level/module/time filters, event-code/English
message/task-ID search, cursor-based history and live following, and JSONL export.
The management service writes an allowlisted event catalog to `/data/logs/`:
up to five 2 MiB segments (10 MiB total). Events survive container restarts.
These logs intentionally exclude raw child output, credentials, subscription URLs,
file names and initialization tokens. Existing container logs are unchanged.
Both event queries and exports require an authenticated administrator and the
existing Host/CSRF checks. No extra service, socket mount, runtime or network access
is required. Preserve the data directory when migrating or backing up the service.

Capacity fields can be edited in B/KiB/MiB/GiB/TiB without rounding their byte
values. Values outside JavaScript's safe integer range are displayed exactly
but must be reduced to the supported editing range before saving through the UI.


The **About TeleVault** page presents the executable's real version, source revision,
Go runtime and platform, copyable build information, source links and locally bundled
WebUI license notices. It works offline and does not change setup progress.
