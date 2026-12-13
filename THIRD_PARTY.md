# Third-Party Notices

TeleVault itself is licensed under the Mozilla Public License 2.0; see
[LICENSE](LICENSE). This file records the third-party components used by the
Go program and the components that are deployed next to it but are not part of
the TeleVault container image.

License facts below were verified on 2026-12-13 against the module source in
the Go module cache (`go mod download` for the current `go.mod`) and against
the following upstream source trees:

- tdl v0.20.4: <https://github.com/iyear/tdl/tree/v0.20.4>
- v2rayN 8.0.5 (including `v2rayN.WebAPI`):
  <https://github.com/2dust/v2rayN>

## Embedded WebUI

The Vue 3 runtime and Lucide icons are bundled with the application. Vite
collects their license texts in `web/dist/licenses.md` during the frontend
build. The embedded server exposes that file at `/licenses.md`.

## Scope and license collection

The TeleVault OCI image ships the statically linked Go executable.
During the image build, `scripts/notices.sh OUTPUT_DIR` copies the license and
notice files of every Go module required by `go.mod` into `OUTPUT_DIR`; the
Containerfile installs that directory at `/licenses/go`. The script reads the
module list from `go mod download -json` and parses it with a short Go helper,
so Python and jq are not required. It must be run from the repository root and
expects an empty output directory. It also records the Go runtime license from
`GOROOT`.

The `tdl` executable and `v2rayN.WebAPI` are **not** included in the TeleVault
image. They are installed and run separately, so their license texts are not
copied into the image by `scripts/notices.sh`. Their license terms are recorded
below for operators and redistributors.

## Go runtime

| Component | Version | License | Notes |
| --- | --- | --- | --- |
| Go runtime and standard library | 1.27.5 | BSD-3-Clause | Statically linked into the TeleVault binary. `GOROOT/LICENSE` and `GOROOT/PATENTS` are collected by `scripts/notices.sh`. |

## Go module dependencies

All modules and versions below are the ones required by the current `go.mod`.

| Module | Version | License | Use / notes |
| --- | --- | --- | --- |
| `github.com/dustin/go-humanize` | v1.1.0 | MIT | Indirect; reached through `modernc.org/libc`. |
| `github.com/go-telegram/bot` | v1.31.1 | MIT | Telegram Bot API client. |
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause | Indirect; platform support code in `modernc.org/libc` (selected by the Linux build). |
| `github.com/mattn/go-isatty` | v0.0.24 | MIT | Indirect; platform-dependent dependency of `modernc.org/libc` (not selected by the Linux build). |
| `github.com/ncruces/go-strftime` | v1.1.0 | MIT | Indirect; platform-dependent dependency of `modernc.org/libc` (not selected by the Linux build). |
| `github.com/pelletier/go-toml/v2` | v2.4.3 | MIT | TOML configuration parser. |
| `github.com/remyoudompheng/bigfft` | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause | Indirect; reached through `modernc.org/mathutil`. |
| `golang.org/x/sys` | v0.51.0 | BSD-3-Clause | Low-level Unix system calls. The module also ships a `PATENTS` file, which is collected with the license. |
| `modernc.org/libc` | v1.80.1 | BSD-3-Clause | C runtime support for the pure-Go SQLite driver. Its `LICENSE-3RD-PARTY.md` contains additional notices for Go (BSD-3-Clause), musl libc (MIT), go-netdb (MIT) and NixOS/nixpkgs (MIT). |
| `modernc.org/mathutil` | v1.7.1 | BSD-3-Clause | Indirect; integer math support used by `modernc.org/libc`. |
| `modernc.org/memory` | v1.12.1 | BSD-3-Clause | Indirect; memory allocator used by `modernc.org/libc`. It also ships `LICENSE-GO` and `LICENSE-MMAP-GO` (both BSD-3-Clause) plus a separate logo attribution file. |
| `modernc.org/sqlite` | v1.64.0 | BSD-3-Clause | Pure-Go SQLite driver. The module embeds SQLite 3.54.1 (public domain) and sqlite-vec v0.1.9 (MIT). `LICENSE-SQLITE`, `LICENSE-SQLITE_VEC` and the full transitive `LICENSE-3RD-PARTY.md` are collected. |

License texts are installed under `/licenses/go/<module>@<version>/`.
`/licenses/go/MODULES.txt` maps each module and version to its collected
license files; `/licenses/go/go-runtime/` holds the Go runtime notices.
TeleVault's own `LICENSE` and this file are installed directly under
`/licenses/`.

## Components deployed separately (not in the TeleVault image)

### tdl 0.20.4

- License: **GNU Affero General Public License, version 3 (AGPL-3.0)**. The
  upstream `LICENSE` file is the full GNU AGPL v3 text and the upstream README
  states "AGPL-3.0 License".
- Copyright/upstream: the `iyear/tdl` project,
  <https://github.com/iyear/tdl>.
- Use in TeleVault: `internal/vault/tdl.go` pins v0.20.4 and invokes a
  user-supplied `tdl` executable as a separate process. The TeleVault image
  does not contain tdl and does not link against it. `scripts/fetch-tdl.sh`
  downloads the v0.20.4 release archive, verifies its SHA-256 digest, and
  extracts `tdl` together with its `LICENSE`; operators mount that directory
  at `/opt/tdl` (see `config.example.toml`).
- Redistribution note: anyone who redistributes tdl or a modified version must
  comply with AGPL-3.0, including the corresponding source-code offer and the
  network-use provisions where they apply. TeleVault's own MPL-2.0 code is not
  a modified version of tdl.

### v2rayN.WebAPI 8.0.5

- License: **GNU General Public License, version 3 (GPL-3.0)**. The upstream
  repository's `LICENSE` is the GNU GPL v3 text, and
  `v2rayN/Directory.Build.props` declares
  `<PackageLicenseExpression>GPL-3.0</PackageLicenseExpression>` with author
  `2dust`. The `v2rayN.WebAPI` project has no separate license and is covered
  by the repository license.
- Copyright/upstream: the `2dust/v2rayN` project,
  <https://github.com/2dust/v2rayN>.
- Use in TeleVault: `internal/proxy` talks to a separately deployed
  `v2rayN.WebAPI` instance over its HTTP API; the TeleVault image does not
  contain or link v2rayN code. `v2rayN.WebAPI` has its own Containerfile and
  release packaging.
- Redistribution note: anyone who redistributes v2rayN or a modified version
  must comply with GPL-3.0, including source availability.

## Reproducing the license bundle

From the repository root:

```sh
bash scripts/notices.sh /tmp/televault-notices
```

The output directory must be empty or not yet exist. The script requires Go
and bash plus standard file utilities; it does not assume Python or jq are
installed.
