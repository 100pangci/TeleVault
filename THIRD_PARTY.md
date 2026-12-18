# Third-Party Notices

TeleVault itself is licensed under the Mozilla Public License 2.0; see
[LICENSE](LICENSE). This file records the third-party components distributed
in the TeleVault container image, the components distributed in the separate
v2rayN container image, and the build-only tooling that is not shipped.

The pins below correspond to `go.mod`, pinned binary releases and the
following source trees. Tagged releases also attach `tdl-source.tar.gz` and
`v2rayn-source.tar.gz` with hashes in `SHA256SUMS`:

- tdl v0.20.4-televault.4: <https://github.com/100pangci/tdl/tree/v0.20.4-televault.4>
- v2rayN 8.0.6 at revision `c7d410653685b9a656335ac69690d40bf219d141`:
  <https://github.com/2dust/v2rayN/tree/c7d410653685b9a656335ac69690d40bf219d141>

## What each image contains

| Image | Contents | License artifacts |
| --- | --- | --- |
| `televault` (main) | Statically linked Go executable, embedded Vue web interface, tdl security rebuild | `/licenses/LICENSE`, `/licenses/THIRD_PARTY.md`, `/licenses/SOURCE`, `/licenses/go/`, `/licenses/webui/licenses.md`, `/licenses/tdl/LICENSE`, `/licenses/tdl/SOURCE` |
| `televault-v2rayn` | Official upstream v2rayN WebAPI release bundle and a small entrypoint | `/licenses/v2rayn/LICENSE`, `/licenses/v2rayn/SOURCE`; Debian license texts remain under `/usr/share/common-licenses` |

The main image does not contain v2rayN. The v2rayN image does not contain
TeleVault. Either image can be deployed without building on the host.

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

## Embedded web interface

The runtime image contains the built Vue bundle, not `node_modules`.

| Component | Version | License | Use |
| --- | --- | --- | --- |
| Vue | 3.5.47 | MIT | Web interface runtime. |
| Beer CSS | 5.0.3 | MIT | Local, selected CSS modules only; no font, JS loader, or dynamic color library is bundled. |
| Lucide (`lucide-vue-next`) | 1.0.0 | ISC | Icons; the Lucide license also records MIT-licensed portions derived from Feather. |

Vite collects the license texts of bundled dependencies in
`web/dist/licenses.md` during the frontend build. The image installs that file
at `/licenses/webui/licenses.md`, and the embedded server serves it at
`/licenses.md`.

Build-only tooling includes Node.js 24, TypeScript, Vite, Vue tooling and the
Playwright test browser. It is present only in the builder stages and is not
included in the published runtime image.

## tdl 0.20.4-televault.4 (bundled in the main image)

- License: **GNU Affero General Public License, version 3 (AGPL-3.0)**. The
  upstream `LICENSE` is the full AGPL v3 text and the upstream README states
  "AGPL-3.0 License".
- Copyright/upstream: the `iyear/tdl` project,
  <https://github.com/iyear/tdl>.
- Distribution: the temporary TeleVault Linux rebuild is downloaded during the
  image build, verified against the release SHA-256, and installed unmodified
  at `/opt/tdl/tdl`. The image does not use an external tdl mount.
  `internal/vault/tdl.go` pins the compatible version and invokes tdl as a
  separate process over its documented CLI.
- Architecture pins:
  - amd64 `tdl_Linux_64bit.tar.gz`:
    `2f9b5ad154296b40d3a0bcfb3c40c83b0854f5d2076b12b39d86459aacad1539`
  - arm64 `tdl_Linux_arm64.tar.gz`:
    `b6a6029597219e4ce4c9981dbeeabce71bdd94926c86b2caf31f3ea2439f21f6`
- Source offer: `/licenses/tdl/SOURCE` records the exact fork tag, release
  URL, artifact name and SHA-256. Corresponding source for the pinned release
  is published at <https://github.com/100pangci/tdl/tree/v0.20.4-televault.4>. Anyone who
  redistributes the image or a modified tdl must preserve the AGPL license and
  source offer and comply with AGPL-3.0, including its network-use provisions
  where they apply.
- TeleVault's MPL-2.0 code is not a modified version of tdl and does not link
  against it.

## v2rayN.WebAPI 8.0.6 (separate image)

- License: **GNU General Public License, version 3 (GPL-3.0)**. The upstream
  repository's `LICENSE` is the GNU GPL v3 text and
  `v2rayN/Directory.Build.props` declares
  `<PackageLicenseExpression>GPL-3.0</PackageLicenseExpression>` with author
  `2dust`. The WebAPI project has no separate license and is covered by the
  repository license.
- Copyright/upstream: the `2dust/v2rayN` project,
  <https://github.com/2dust/v2rayN>.
- Distribution: the `televault-v2rayn` image redistributes the official
  upstream WebAPI release bundle unmodified and adds an entrypoint plus the
  license/source-offer files. The bundle is verified against the release asset
  digest before it is unpacked; its build metadata must match the pinned version,
  source revision and target RID. The bundled proxy cores (Xray, sing-box and
  Mihomo) and geo data come from that same upstream release.
- Version/revision/asset pins:
  - Version `8.0.6`, source revision
    `c7d410653685b9a656335ac69690d40bf219d141`.
  - amd64 `v2rayN-linux-64-WebAPI.zip`:
    `9e594895af499cb0416da21471db010ee1c3fd02c3adc373e32996dc46b4a5e8`
  - arm64 `v2rayN-linux-arm64-WebAPI.zip`:
    `c52b07f6790e7a92d4d6110c458d514490435044ae985ab97be7f50510764e67`
  - Upstream GPL license text SHA-256:
    `c93d1d90b1111eae8bbc9824405d60186e0cc5f3e643d9feb3fa66e7629e7f17`
- Source offer: `/licenses/v2rayn/LICENSE` contains the pinned GPL text and
  `/licenses/v2rayn/SOURCE` names the exact release, source revision, asset and
  SHA-256. Corresponding source is published at
  <https://github.com/2dust/v2rayN/tree/c7d410653685b9a656335ac69690d40bf219d141>.
  Redistributors of the v2rayN image must preserve these files or provide
  equivalent corresponding source as required by GPL-3.0.
- Base image: Microsoft .NET `runtime-deps:10.0` (MIT; see
  <https://github.com/dotnet/runtime/blob/main/LICENSE.TXT>) on Debian. The
  Debian package license texts remain in the image under
  `/usr/share/common-licenses`.
- TeleVault talks to a separately deployed `v2rayN.WebAPI` over its HTTP API;
  the main TeleVault image does not contain or link v2rayN code.

## Reproducing the license bundles

From the repository root:

```sh
bash scripts/notices.sh /tmp/televault-notices
bash scripts/fetch-tdl.sh /tmp/televault-tdl
```

`notices.sh` writes the Go module licenses and the Go runtime notices, and
`fetch-tdl.sh` verifies and extracts the pinned tdl binary and license. The
image build adds the pinned tdl license, the upstream v2rayN license, and the
source-offer files described above. Release archives include `LICENSE`,
`THIRD_PARTY.md`, `licenses.md`, `go-licenses.tar.gz` and `SHA256SUMS`.

The WebUI observability and motion updates use the existing Vue, Beer CSS and
Lucide dependencies and standard Go/TypeScript/browser APIs. No additional
third-party runtime, assets, fonts or animation libraries are introduced.
