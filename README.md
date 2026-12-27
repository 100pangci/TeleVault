# TeleVault

<a name="project-top"></a>

<p align="center"><img src=".github/readme-banner.svg" width="100%" alt="Self-hosted / Telegram — From chat to archive"></p>

<p align="center"><strong>English</strong> · <a href="README.zh-CN.md">简体中文</a></p>

<p align="center"><a href="#guide-1">Quick start</a> &nbsp; · &nbsp; <a href="#guide-2">Storage and archive approval</a> &nbsp; · &nbsp; <a href="#guide-5">Security</a></p>

[Deployment](docs/deployment.md) · [Storage](docs/storage.md) · [WebUI screenshots](docs/webui/README.md) · [MPL-2.0](LICENSE) · [Third-party notices](THIRD_PARTY.md)

TeleVault archives Telegram media on a Linux NAS. Send a link to your private bot, forward a file as the owner, or paste a link into the WebUI. TeleVault downloads it to staging, verifies the archive copy with SHA-256 and records a receipt before cleaning up the staged file.

**The archive disk does not have to stay mounted.** For example, download to an SSD while a VeraCrypt volume is locked. Unlock and mount the volume on the host later, review the pending files in Telegram or the WebUI, then approve the batch. For an always-on disk, use automatic archiving instead.

Only archive material you have permission to save. TeleVault uses the signed-in account's access, skips protected messages and does not unlock volumes. Staging is not a backup.

![TeleVault overview with download activity, storage and connections, using sample data](docs/webui/daily-overview-light.webp)

<a name="guide-1"></a>

## Quick start

You need Linux (`amd64` or `arm64`), Docker Compose v2 or rootless Podman 5+, a Telegram user account, a bot created with [BotFather](https://t.me/BotFather), and a working proxy node or subscription. TeleVault requires both **v2rayN WebAPI and SOCKS5**; a SOCKS endpoint alone is not sufficient.

The [application image](Containerfile) includes the Go service, embedded Vue WebUI, SQLite queue and checksum-verified temporary security build of [tdl 0.20.4-televault.4](https://github.com/100pangci/tdl/releases/tag/v0.20.4-televault.4) executable. [v2rayN WebAPI 8.0.6](deploy/v2rayn/Containerfile) runs separately. The normal WebUI deployment needs no compiler, host tdl installation or hand-written TOML.

### Fresh install with Docker Compose

The [standalone stack](deploy/compose/compose.yaml) uses named volumes. If you want files in a particular NAS directory or use removable storage, choose [host directories](#host-directories-and-removable-disks) **before the first start**. For an existing installation, see [upgrades](#updates-and-compatibility) instead.

The templates default to GHCR `:latest` and `:8.0.6`. These are **release** tags, not the tags published by pushes to `main`. The example explicitly selects the Docker Hub main builds for [TeleVault](https://hub.docker.com/r/ywpc05/televault/tags) and [v2rayN](https://hub.docker.com/r/ywpc05/televault-v2rayn/tags).

```sh
git clone https://github.com/100pangci/TeleVault.git
cd TeleVault/deploy/compose

# Run once. Generate a private management key without printing it or replacing an existing .env.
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

Keep `.env` private. You will need the same management key in the browser. The default listener is **`0.0.0.0:8086`**. Before starting, set `TELEVAULT_BIND=127.0.0.1` in `.env` for local access only, or set `TELEVAULT_PORT=8090` if 8086 is occupied. See [all Compose options](deploy/compose/.env.example).

```sh
# From deploy/compose, for the standalone named-volume setup
docker compose --env-file .env -f compose.yaml up -d
docker compose --env-file .env -f compose.yaml ps
```

| Compose service | Role | Network and storage |
| --- | --- | --- |
| `televault` | `serve`: WebUI, bot, queue, tdl and archiver | `televault-internal` only; no published ports. Read-only root filesystem, writable data, staging and archive volumes. |
| `ui-forward` | Same image, `ui-forward` command | Ingress and internal networks. Forwards the published port only to `televault:8080`; no application data mounts. Read-only root filesystem. |
| `v2rayn` | Separate proxy and management API | Internal and egress networks. Own persistent `/data` volume; root filesystem is not set read-only. Ports 5080 and 10808 are not published. |

**Already running v2rayN?** Use [existing-proxy Compose](deploy/compose/compose.existing-proxy.yaml) **instead**. It still runs `televault` and `ui-forward`. Create the internal network and attach your proxy with alias `v2rayn` as shown in the [deployment guide](docs/deployment.md). Keep the proxy's outbound network. Only `TELEVAULT_IMAGE` is needed to select the app build in this mode.

**Rootless Podman:** the [Quadlet guide](docs/deployment.md#rootless-podman-quadlet) uses user systemd and Podman's port forwarding, not `ui-forward`. The [installer](scripts/install-quadlet.sh) accepts `--image` for the app, `--archive` for a dedicated parent and `--with-proxy` for the optional proxy. When using `edge`, also set `Image=docker.io/ywpc05/televault-v2rayn:edge` in the installed `v2rayn.container` if using the bundled proxy, then run `systemctl --user daemon-reload` before starting. Compose `.env` settings do not configure Quadlet.

### First login and test download

1. In a private terminal, find the generated **one-time setup token** in `docker compose --env-file .env -f compose.yaml logs televault` or the Quadlet journal. Until setup completes it is also stored at `/data/setup-token`. Open `http://NAS_IP:8086` (adjust the port if changed) and create a 12–256 character administrator password. The setup token is **not** the proxy key or bot token. See [token recovery and secret-file setup](docs/deployment.md#administrator-setup-token).
2. **Connect v2rayN:** save `http://v2rayn:5080`, `socks5://v2rayn:10808` and the management key. Import a subscription or load existing nodes, select a node and test it. Refreshing a subscription does not select a running node. TeleVault sets enabled subscriptions to a daily refresh via v2rayN's own scheduler, including on an existing instance.
3. **Telegram:** sign in by QR code or phone, entering the verification code and two-step password if prompted. Save and identify the bot with its BotFather token. Under **Authorized users**, choose **Detect account**. The numeric Owner ID must match the signed-in user, not the bot, and must be included in the allowlist. Only add people you trust to submit links using this account's access.
4. **Staging and Storage targets:** choose limits and the default target. A fresh database starts with `media` → `direct` → `/archive`. Change this **before submitting anything** if the disk is not permanent.
5. Run **Environment checks**, then **Services → Start bot and scheduler**. Send `/start` in a private chat with the bot, then try a small permitted message link. Alternatively, submit one link in **Tasks**. For `mount_confirm`, approve the list when the volume is ready. Verify `COMPLETED` and the file at the destination, not just a 100% download indicator.

<a name="guide-2"></a>

## Storage and archive approval

| Strategy | When TeleVault writes |
| --- | --- |
| `direct` | To a permanent writable directory at or below `/archive`. Does **not** wait for a disk. |
| `mount_auto` | Automatically when the target itself is a verified writable submount with matching device and filesystem type, and sufficient space. |
| `mount_confirm` | After the same checks, enough room for the full batch plus `MinFree`, and approval by the owner in private chat or an authenticated WebUI administrator. |

Each job keeps its **target name**. Changing the default only affects new jobs. Removing a target leaves its jobs waiting; changing the path under the same name redirects pending files. Check partially archived batches before changing paths.

### Host directories and removable disks

Use [the host override](deploy/compose/compose.host.yaml) with **both** Compose files on every invocation, e.g. `docker compose --env-file .env -f compose.yaml -f compose.host.yaml up -d` from `deploy/compose`. First create [dedicated writable directories](docs/deployment.md#docker-compose) and set these three variables in `.env`:

| Host variable | Container path | Contents |
| --- | --- | --- |
| `TELEVAULT_DATA_HOST` | `/data` | Private local state: SQLite, administrator and proxy settings, bot credentials, Telegram session, manifests, receipts and events. |
| `TELEVAULT_STAGING_HOST` | `/staging` | Temporary downloads isolated by task ID. Keep separate from data and archive storage. |
| `TELEVAULT_ARCHIVE_HOST` | `/archive` | Permanent destination or **parent** of dynamic mounts. The container can access the exposed tree, not just the configured target. |

For a removable or encrypted volume:

1. Set `TELEVAULT_ARCHIVE_HOST=/srv/vault` for a dedicated parent. The override uses `rslave` to propagate host mount events. **Do not bind the removable disk itself**: a direct bind can keep the old filesystem attached after host unmount.
2. Unlock and mount the disk at `/srv/vault/disk` on the host. Check propagation and the actual mount, not the empty directory beneath it:

   ```sh
   findmnt -T /srv/vault -o TARGET,PROPAGATION
   findmnt -M /srv/vault/disk -o TARGET,MAJ:MIN,FSTYPE,OPTIONS
   ```

3. In **Storage targets**, set the container path `/archive/disk`, choose `mount_auto` or `mount_confirm`, and enter the mounted `MAJ:MIN` and `FSTYPE`. Compare with **Mount status**. A directory or same-filesystem bind is not sufficient. Device numbers may change or be reused, especially with device-mapper; verify the volume on the host before updating the baseline.

The scheduler can start with a configured mount target offline. Files stay staged; TeleVault never falls back to the underlying directory. See [Linux propagation and mount checks](docs/storage.md).

### What gets approved and saved

- **Refuse one task** — Expand a staged or deferred task in **Tasks** and choose **Refuse archive** beside **Archive now**. Its staged files are retained. Automatic retries and **Archive all** skip it until you choose **Archive now** for that task. Telegram owners can use the same buttons on their task cards or `/refuse TASK_ID` and `/archive TASK_ID`.
- **Request vs. approval:** `/archive_all` or **Archive all** on the Tasks page schedules eligible staged and waiting jobs and reopens deferred batches. It does **not** authorize a write. The owner's paginated Telegram card groups files by target. Approving that card or the corresponding WebUI request covers only the displayed batch on that mount. A changed mount identity or newly added files require fresh approval. Declining silences that mount until explicitly retried or remounted.
- **Undo approval** — The five-second countdown starts once Telegram accepts the progress card or the WebUI reports that its undo button is visible, whichever happens first. If neither succeeds within 30 seconds, TeleVault revokes the approval and retains the staged batch for retry.
- **Cancel archive batch** — Once the five-second window expires, use the Telegram progress card or the Storage page to hold only unfinished jobs in the approved batch. Files already committed and recorded receipts stay in place. New downloads can still request approval. Restore a held job using the waiting filter in Tasks or retry its batch in Storage. `/archive_all` skips cancelled and refused jobs.
- **Progress:** TeleVault moves the live card below newer messages and retires stale controls. After approval, one owner progress card per target shows copied bytes, verified files and completed tasks. The final card reflects completion or cancellation and retires obsolete actions.
- **Layout:** `/staging/<task-id>/12345_678_clip.mp4` becomes `/archive/disk/12345_678_clip.mp4`, **not** a task-ID subdirectory. The staged name includes tdl's dialog ID, message ID and sanitized filename. An identical file can be reused after verification. A different file with the same name is preserved; the new copy gets a suffix such as `12345_678_clip (<task-id>).mp4`.
- **Completion:** TeleVault verifies SHA-256, commits without overwriting and records the actual destination in `/data/receipts/`. Only after every file has a receipt recorded in SQLite does the task become `COMPLETED`. Cleanup rechecks the staged digest before deleting the copy.

## Bot reference

Only allowlisted **private chats** are accepted. Send up to ten message links, one per line. The following are separate examples; replace the channel, topic and message IDs with your own.

```text
https://t.me/channel_name/123
https://t.me/c/123456789/42/567
/album https://t.me/channel_name/123
/history https://t.me/channel_name 100 200 mp4,mkv
/history https://t.me/c/123456789/42 2026-01-01 2026-01-03 jpg
```

- `/album` matches the anchor's media group within ten message IDs on either side. `/history` takes a channel/group or topic link, **inclusive** ID bounds (up to 10,000 IDs) or UTC dates (up to 31 calendar days), and an optional comma-separated extension filter. A trailing number in the history link is a **topic ID**. Confirm the download separately from any later archive approval.
- The signed-in owner may send or forward documents, video, animations, audio, voice notes, video notes and photos. tdl matches the owner's outgoing message in the bot conversation by bot identity, timestamp, caption and available media metadata. It does not download via Bot API or reuse Bot API message IDs as MTProto IDs. If the match is ambiguous, resend separately or use the original message link.

| Commands | Action |
| --- | --- |
| `/start`, `/help`, `/settings`, `/language zh-hans` | Help and language. `/lang` also accepts `zh-hant` and `en`. |
| `/queue`, `/tasks FAILED,PAUSED`, `/task TASK_ID` | List your tasks, optionally filtered by state, or inspect one. |
| `/confirm TASK_ID` | Release a history request from `CONFIRM` for download. **Not** mount approval. |
| `/pause TASK_ID`, `/resume TASK_ID`, `/cancel TASK_ID` | Control a download. Pausing or cancelling does not delete staged data. |
| `/retry TASK_ID`, `/clean TASK_ID [TASK_ID...]` | Retry a failed/cancelled task, or explicitly delete selected failed/cancelled tasks' staging files. |
| `/status`, `/storage`, `/flush` | Check proxy and staging, inspect targets, or bring forward the next check for waiting jobs. |
| `/archive TASK_ID`, `/archive_all` | Request archiving for one job or, **owner only**, all eligible staged/waiting jobs. |
| `/refuse TASK_ID` | The owner can refuse one of their own staged tasks without deleting its files. Use `/archive TASK_ID` to request it again. |
| `/clean_all` | **Owner only**. Preview idle staging across all users, pages and filters. Confirm in the same interface within two minutes to permanently remove eligible files. Also available in `/storage` and WebUI Tasks. |
| `/node`, `/node NODE_ID` | **Owner only:** list nodes or switch and recheck the proxy. |

## Operations and troubleshooting

The responsive [WebUI](docs/webui/README.md) supports English, Simplified and Traditional Chinese, and system/light/dark themes. **About TeleVault** shows the running revision, version, platform, Go runtime and bundled license notices without requiring Internet access.

| Symptom | What to check |
| --- | --- |
| WebUI works, bot silent | Starting phone/QR login, signing out locally or stopping services disables the bot and scheduler. Cancelling login does not re-enable them. Verify the account and allowlist, rerun checks and start services. Look for `proxy_online` and `bot_ready` in **System logs**. |
| `proxy_offline` | Check the WebAPI key, running node, routing and SOCKS port in the WebUI. TeleVault verifies Telegram connectivity through SOCKS5. Failed checks interrupt downloads and put them back in the queue; there is no direct fallback. [Proxy details](docs/proxy.md). |
| Sending a link returns an existing task | TeleVault reuses the same user's matching request for the same target name, even if it already completed. Failed and cancelled jobs are excluded from this check. |
| `RETRY_WAIT` or insufficient staging space | Defaults: 50 GiB staging limit, 5 GiB free reserve, `Limit=2` parallel files and `Threads=4` per file. A known batch larger than the limit fails; temporary space pressure retries. |
| `STAGED` or `WAITING_FOR_VOLUME` | Check the target name, mount, device, filesystem, permissions and free space. Reason `confirm` means awaiting approval; `declined` means deferred. Waiting jobs retry after about 10 seconds. `/flush` advances the check; it cannot approve a batch. |
| Progress changes after restart | One tdl process owns the namespace at a time. Jobs reuse their saved manifest with `--restart --skip-same`; partial files restart from the beginning. Speed is sampled from file sizes, not network traffic. Unknown totals have no ETA. |

**Capacity fields** convert exactly between B, KiB, MiB, GiB and TiB. Existing values above JavaScript's safe integer range display exactly but must be reduced before saving edits.

**Optional CLI:** `televault -config PATH check` validates a TOML file, not a running deployment. Set `Owner` and `Users` in a private copy of [config.example.toml](config.example.toml) first. `health`, `nodes` and `switch NODE_ID` use that configuration and its proxy credential file, not the WebUI's `/data/management.json`. For a WebUI-only install, use **Environment checks** instead.

**Overview** counts staged files and verified receipts from retained SQLite records, including cleaned files, with a 30-second cache. **System logs** supports filtering, search, live follow and JSONL export. It keeps up to five 2 MiB segments under `/data/logs/` and excludes raw subprocess output, filenames, subscription URLs and credentials. Container startup logs are separate and can contain the setup token.

<a name="guide-5"></a>

## Security

- Keep the WebUI off the public Internet. IP literals and `localhost` work by default. For DNS names, list trusted hosts separated by commas in `TELEVAULT_UI_HOST` (Compose) or `TV_HOST` (Quadlet). Preserve the original `Host` at the reverse proxy. For direct HTTPS, mount the certificate and key read-only and set `TV_TLS_CERT` and `TV_TLS_KEY` on the app container.
- Keep the app on its internal network. Do not use host networking or publish the proxy ports. Protect `.env`, `/data`, proxy data and their backups. Never commit credentials or paste startup logs into issues.
- Standard Docker bind mounts must be writable by UID/GID `10001:10001`. For rootless Podman Compose set `TELEVAULT_USERNS_MODE=keep-id:uid=10001,gid=10001`. Use Quadlet if your Compose provider cannot deliver environment-backed secrets with the required ownership.
- Keep SELinux enforcing. The host override and Quadlet use `:Z`/`:z` on **dedicated** directories. Never recursively relabel `/mnt`, a home directory or unrelated disks. Check UID mappings, parent traversal and the newly mounted filesystem's label separately. Do not grant mount privileges.

## Updates and compatibility

1. Stop writers and back up data (including sessions and receipts), staging, archives, configuration and the proxy volume. Keep the same paths, ownership, namespace, `.env` and Compose file set. **Do not run `down -v`.**
2. For the standalone named-volume example, run the following from `deploy/compose`. If using host paths, append `-f compose.host.yaml` after the base file in **every** command. Recreate both app services together so the forwarder does not retain an old image.

   ```sh
   docker compose --env-file .env -f compose.yaml pull
   docker compose --env-file .env -f compose.yaml up -d --force-recreate
   ```

3. Verify the revision in **About**, service status and storage targets. For legacy queues, explicitly map missing target names before resuming writes. Old nested receipts remain valid; existing archives are not moved. Do not reuse the former Python database. See [migration notes](docs/storage.md#upgrade--升级).

[Image publishing](.github/workflows/ci.yml) targets GHCR and optionally Docker Hub. `main` publishes `edge` and `sha-<full TeleVault commit>` for both images. A `v*` tag publishes the app's release tag and the proxy's upstream version; stable tags also publish `latest`. Pin a verified digest for reproducible deployments. The proxy image's OCI revision identifies **v2rayN**, not TeleVault. See [release configuration](docs/deployment.md#release--发布).

## Validation

See [automated checks and live acceptance](docs/acceptance.md) for Go, Playwright, Compose, real Linux mounts and proxy integration tests. Use disposable storage, not a production NAS. The [weekly upstream workflow](.github/workflows/upstream.yml) uses [`scripts/upstream.sh --update`](scripts/upstream.sh) to verify changed upstream pins and propose tested updates. Automatic merging requires repository auto-merge, `UPSTREAM_AUTO_MERGE=true` and an appropriate `UPSTREAM_TOKEN`.

---

<p align="center"><a href="https://github.com/100pangci">100pangci</a> &nbsp; · &nbsp; <a href="#project-top">↑ TeleVault</a></p>
