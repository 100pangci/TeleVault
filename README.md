# TeleVault

[简体中文](README.zh-CN.md) · [MPL-2.0](LICENSE) · [Third-party notices](THIRD_PARTY.md)

TeleVault archives permitted Telegram media on a Linux host. One Go binary serves a local Vue web interface, owns the SQLite WAL queue, and runs a pinned [tdl 0.20.4](https://github.com/iyear/tdl/releases/tag/v0.20.4) process for export and download. A host storage agent can validate and commit staged files over a restricted Unix socket; the application container never needs volume keys or the destination filesystem.

**Development build awaiting live acceptance.** Start with disposable media. Staging is not a backup. Only archive material you may lawfully save. TeleVault does not auto-join groups.

## Quick start (zero config)

Use Podman 5+ (or Docker) on Linux. The image contains the web interface; no configuration file is required for the first start. Build the local image used by the default Quadlet unit:

```bash
podman build -t localhost/televault:dev -f Containerfile .
podman network inspect televault-internal >/dev/null 2>&1 ||
  podman network create --internal televault-internal
podman run -d --name televault --restart=unless-stopped \
  --network televault-internal \
  --publish 127.0.0.1:8080:8080 \
  --volume televault-data:/data:U \
  --volume televault-staging:/staging:U \
  localhost/televault:dev
```

Podman’s `:U` makes named-volume ownership writable by the image user (10001). For Docker, remove `:U`; use the image-owned named volumes or bind mounts owned by UID 10001.

Open <http://127.0.0.1:8080>. The first visit creates the administrator password (12–256 characters). Then enter the BotFather token, the numeric Telegram owner ID and allowed users, the SOCKS5 and WebAPI proxy endpoints, and the storage backend. Settings are stored under `/data` (`admin.json`, `management.json`, `tasks.db`).

Container defaults:

| Variable | Default | Meaning |
| --- | --- | --- |
| `TV_LISTEN` | `:8080` in the image; `127.0.0.1:8080` in the bare binary | HTTP(S) listen address inside the container. |
| `TV_DATA` | `/data` | Persistent state. |
| `TV_HOST` | empty | Extra allowed Host header, including the port when the browser sends one. By default only `localhost`, `127.0.0.1` and `[::1]` are accepted. |
| `TV_TLS_CERT`, `TV_TLS_KEY` | empty | Serve HTTPS directly. Set both to readable file paths. |
| `TV_STAGES` | empty | Additional staging directories accepted by the web configuration. |

The published port is bound to host loopback only. Do not publish it on a public interface without TLS and a correct Host allowlist; see [Security](#security).

The container runs as UID/GID 10001, keeps only `/data` and `/staging` writable, and has no shell. `tdl` is not bundled; mount a pinned copy at `/opt/tdl` to enable downloads. The web interface and queue work without it.

## Quadlet

On a fresh system, install the pinned external tdl, host agent, private local archive and user units without editing TOML. This needs Go, curl, Podman and the local image. The target `~/.local/share/televault/archive/Telegram` is for non-removable storage only. For existing installations use the manual instructions below instead. You can connect an existing proxy.

```bash
bash scripts/install-quadlet.sh --with-tdl --local-storage
systemctl --user start televault.service
```


Quadlet provides a persistent rootless user service. It can optionally pull registry images through Podman auto-update.

```bash
units="$HOME/.config/containers/systemd"
data="$HOME/.local/share/televault"
mkdir -p "$units" "$data/data" "$data/staging" "$data/tdl"
chmod 700 "$data/data" "$data/staging"
cp deploy/quadlet/vault.network deploy/quadlet/televault.container "$units/"
systemctl --user daemon-reload
systemctl --user start televault.service
loginctl enable-linger "$USER"   # optional: keep running after logout
journalctl --user -u televault -n 40
```

Alternatively, `bash scripts/install-quadlet.sh` installs the units and creates the private data directories. Add `--image ghcr.io/OWNER/televault:latest` to select a registry image, and `--with-proxy` to install the v2rayN units as well.

The unit publishes `127.0.0.1:8080`, mounts the data, staging and pinned tdl directories, joins the internal network, and uses a read-only root filesystem. Uncomment the optional `TV_HOST`, TLS, configuration, secret, or storage-agent socket lines as needed.

The default image is `localhost/televault:dev` with `Pull=never`. For registry auto-update, set `Image=ghcr.io/OWNER/televault:latest`, remove `Pull=never`, and add `AutoUpdate=registry`; then:

```bash
systemctl --user enable --now podman-auto-update.timer
podman auto-update
```

Auto-update needs a registry image and a mutable tag. The release workflow publishes `ghcr.io/<repository>:<version>` and `:latest` only for successful `v*` tag builds.

## Proxy and tdl

TeleVault is designed to reach Telegram only through a SOCKS5 proxy. The bundled [v2rayN WebAPI 8.0.5](https://github.com/2dust/v2rayN/releases/tag/8.0.5) deployment builds an independent image from the checksum-pinned official release. Management binds to host loopback only. Do not expose the management API or SOCKS ports publicly.

```bash
rid=linux-x64; if [ "$(uname -m)" = aarch64 ]; then rid=linux-arm64; fi
podman build -f deploy/v2rayn/Containerfile --build-arg RID="$rid" \
  -t localhost/televault-v2rayn:8.0.5 deploy/v2rayn
( set -C; openssl rand -hex 32 > "$HOME/.config/televault/webapi" )
podman secret create televault-webapi "$HOME/.config/televault/webapi"
cp deploy/quadlet/{vault.network,vault-out.network,v2rayn-data.volume,v2rayn.container} "$units/"
systemctl --user daemon-reload
systemctl --user start v2rayn.service
```

The application joins the internal `televault-internal` network and resolves the proxy as `v2rayn`. For an existing proxy, attach it to `televault-internal` with alias `v2rayn`, then set the actual endpoints in the web interface or `config.toml`. Never attach TeleVault to a public or host network. See [proxy notes](docs/proxy.md).

Install a pinned tdl and mount it at `/opt/tdl`:

```bash
tdl_dir="$HOME/.local/share/televault/tdl"
if [ -d "$tdl_dir" ]; then rmdir "$tdl_dir" || exit 1; fi
bash scripts/fetch-tdl.sh "$tdl_dir"
```

The Quadlet unit already mounts that directory. For the one-off container add `--volume "$HOME/.local/share/televault/tdl:/opt/tdl:ro,z"`. Only the deployment configuration may specify another executable path.

## Storage agent

Archiving is performed by the host-side agent. It validates the staged file digest and size, re-checks the mounted volume, and commits atomically. The application only talks to it through a private Unix socket.

```bash
go build -o "$HOME/.local/bin/televault-storage" ./cmd/storage-agent
cp -n storage-agent/config.example.toml "$HOME/.config/televault/agent.toml"
cp deploy/systemd/televault-storage.service "$HOME/.config/systemd/user/"
```

Edit `agent.toml`: set `staging` to the host path mounted at `/staging` and configure one or more backends. The example uses a VeraCrypt volume pattern `^volume([0-9]+)\.hc$`; replace it with your own numbering scheme. `kind = "local"` is for a dedicated ordinary directory and must never be used for removable storage. For a dry run, use `kind = "local"`, an ordinary `mount_point`, and `subdirectory = "Telegram"`. See [storage](docs/storage.md).

The web interface may add, remove, and reorder backends only within the `kind`, `scan_dir`, and `mount_point` combinations authorized in `agent.toml`; changing a destination requires editing that host file and restarting the agent. Check the live state with:

```bash
televault-storage -status -socket "$XDG_RUNTIME_DIR/televault/agent.sock"
```

Uncomment the socket mount in `televault.container`, then:

```bash
systemctl --user daemon-reload
systemctl --user enable --now televault-storage.service
```

## Web interface and bot usage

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

The logged-in owner can send or forward documents, videos, audio and photos. The service never fetches media via Bot API. tdl exports the owner's conversation with the bot. Matching checks the bot identity, direction, timestamp, caption, type and available name and size. Ambiguous matches are rejected. Resend separately or submit the original link. Bot API message IDs are not reused as MTProto IDs. Albums use the group ID within ten message IDs either side of the anchor.

## Security

- Publish only `127.0.0.1:8080` unless a TLS reverse proxy or another container needs it. Never publish the management API or SOCKS ports.
- For a non-local hostname, set `TV_HOST` to the exact Host header, including the port when present, or terminate TLS at a reverse proxy and preserve the original host.
- To serve HTTPS directly, mount the certificate and key read-only and set `TV_TLS_CERT` and `TV_TLS_KEY`; both files must be readable by UID 10001.
- Keep SELinux enforcing. Use `:z`/`:Z` labels on mounts and inspect AVCs, labels and socket ownership instead of disabling protections.
- Keep the proxy on the internal network. Do not add host networking.
- Keep credentials out of command arguments, Git and logs. The web interface stores the bot token and proxy management key under `/data`; protect that directory and its backups.

## Updates and compatibility

- Container image: the default Quadlet unit uses a local image. For registry builds, enable `AutoUpdate=registry` and `podman-auto-update.timer`, or pull and restart manually.
- Upstream pins: `.github/workflows/upstream.yml` runs weekly. `scripts/upstream.sh --update` downloads the latest tdl release, verifies the published checksums, runs the signed-off CLI contract, verifies the v2rayN bundle and build metadata, and updates the pins. The workflow then runs the full test suite and the real WebAPI integration test before opening a pull request. Provide an `UPSTREAM_TOKEN` secret, set `UPSTREAM_AUTO_MERGE=true` as a repository variable and enable repository auto-merge to merge automatically after checks pass.
- Before a manual upgrade, stop services and back up data (database, session, management settings), staging, receipts, configuration and the proxy volume. Review upstream CLI and WebAPI changes. Do not reuse a former Python database.

## Recovery and maintenance

- `Limit` and `Threads` control tdl parallel files and threads per file. One process at a time owns the namespace. Progress samples file sizes; preallocation, retries and parallel writes can affect estimates. Unknown totals have no ETA.
- In tdl 0.20.4, `--continue` restores logical completed positions and the fingerprint excludes the directory. TeleVault pins a message manifest and uses isolated task directories with `--restart --skip-same`. Partial files restart from scratch. Pause and cancellation retain data. Use the task details to clean staging for a selected failed or cancelled task.
- `STAGED` is not final. Unavailable volumes retry about once per minute or via `/flush`. Only persisted receipts for every file allow `COMPLETED`, followed by digest-checked cleanup. Proxy outages interrupt and requeue downloads and disconnect the bot.
- Before upgrades, stop services and back up data, staging, receipts, settings and the proxy volume.

## Validation

```bash
(cd web && npm ci && npm run build)
go test ./...
go vet ./...
TDL_TEST_BINARY="$HOME/.local/share/televault/tdl/tdl" go test -count=1 -race ./...
bash tests/smoke/live.sh
bash tests/smoke/live.sh forward
```

The last two commands require a live signed-in installation with jq and sqlite3. The forward test prompts for a real document over 20 MiB and a task ID and checks the final receipt. See the [acceptance checklist](docs/acceptance.md).
