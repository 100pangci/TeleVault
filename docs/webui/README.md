# TeleVault WebUI 2.0 — product experience and observability

## Design

The application retains Vue 3, TypeScript, Vite, Go, SQLite, lucide-vue-next and
the Material 3 Expressive-inspired teal design system with **Beer CSS 5.0.3**.
The upstream [release source](https://github.com/beercss/beercss/tree/v5.0.3),
[module documentation](https://github.com/beercss/beercss/blob/v5.0.3/docs/MODULES.md)
and [Material 3](https://m3.material.io/) guidance inform surface, shape, state
and motion roles. Only the existing global, button, card and dialog CSS
modules are bundled. No runtime Node.js, remote resource, font, telemetry
service, or additional UI framework is needed.

- The shell uses responsive navigation, a collapsible rail and a mobile drawer.
  Page headers, semantic surfaces, spacing and typography share design tokens.
  Sidebar labels keep their single-line intrinsic geometry while width animates;
  the main content moves with the rail. The mobile navigation trigger sits in
  the app bar, and the drawer starts below it without obscuring page actions.
  Language, theme, logout and navigation use compact 44px icon controls,
  with a single 60px mobile bar. The browser tab uses a local, embedded
  SVG favicon based on the same teal Vault brand mark. The language and theme menus show the current
  selection and use the same accessible, theme-aware listbox as other forms.
  Wide workspaces and centered settings pages use different content measures.
- The dashboard separates current activity, lifetime file totals, storage,
  connections and recent events. Shared grid tracks and gutters align the
  dashboard cards; paired cards stretch to equal height. The compact featured
  download-rate tile, distinct lifetime totals and aligned event rows give
  these sections different visual weights. Mobile retains two-column metrics.
  It does not invent network traffic or history.
- Download rows retain filters, paging and expanded details during refresh.
  Storage prioritizes live mount status and approvals before target
  configuration, with compact target grids and structured archive records.
- Proxy cards preserve alignment and report subscription state; connection,
  subscriptions and nodes occupy separate regions. Telegram sign-in keeps its
  durable flow, with a centered stable prompt area and separate local-session
  removal action. Staging separates usage, capacity limits, concurrency and
  configuration actions.
- FormField and CapacityField establish a stable label/control/helper/error
  structure. Decimal binary-unit conversion is exact using BigInt; the API
  exposes exact byte strings for large limits. Capacity fields omit redundant
  formatted helper text and retain actionable validation errors. The eight
  selection controls share an anchored menu with viewport-aware placement,
  keyboard navigation, type-ahead, and focus restoration.
- A fixed top loading bar, scoped pending controls and floating toasts leave
  document geometry unchanged. Motion tokens cover entry, selection, drawer,
  dialog, detail, progress and toast transitions, with reduced-motion support.
  The tiny local initial-theme script avoids the wrong-theme first paint.
- System logs is a normal authenticated management page, not a setup step.
  Filters, bounded cursor pagination, live follow, pause, copy and JSONL export
  use the safe event catalog.
- About shows the linked application version, source revision, platform and Go
  runtime, with equal-height information cards, a distinct brand surface,
  copyable build information, project links, Docker Hub image tags and locally embedded WebUI
  license notices. It is not a setup step.

## Archive controls

| Goal | Where to act | Result |
| --- | --- | --- |
| Keep one staged task out of the archive | Tasks → expand the task → **Refuse archive** | **Archive all** skips it until an explicit **Archive now**. |
| Withdraw a mount approval | Storage → **Undo approval** | WebUI and Telegram share a five-second window. A hidden WebUI button cannot start it. If neither channel is ready within 30 seconds, the approval expires. |
| Stop an approved run after that window | Storage → **Cancel archive batch** | Only unfinished tasks in that batch are held. Use the waiting filter to find them or retry the batch in Storage. |
| Discard idle staged files | Tasks → **Clear all staging** | The preview covers every user and page, regardless of the current filter. Review the totals and skipped tasks before confirming permanent removal. |

See [storage and recovery](../storage.md) for delivery, retry and cleanup rules.
The browser cases live in [storage.spec.ts](../../web/storage.spec.ts).

## Persistent observability

Lifetime totals use the existing `files` table, including cleaned records:
successful staged files contribute downloads; durable archive receipts
contribute archive counts and bytes. A low-frequency cached query uses exact
decimal strings and performs no migration or high-frequency SSE scan. Existing
archive identity, mount and confirmation rules remain unchanged.

The independent safe event catalog records allowlisted system, proxy, Telegram,
download, storage and archive events. The original container slog output remains
available separately. The persisted event store retains at most five JSONL files
of 2 MiB each, handles partial final records and isolates write failures from
normal operations. It never forwards arbitrary error strings, raw process
output, tokens or credentials. Read/export routes use the same administrator
security boundary; the reader also validates persisted events against the
catalog.

## Build size

Measured with the same production build toolchain. Raw bytes, not filesystem
allocation. The pre-2.0 baseline was `a66441b7f58ab300d0dde94f5cae140858aa8224`;
the previous main (`7a9c589888eed7e4623c55f19f54f772f6a027d3`) was rebuilt for
the polish comparison.

| Artifact | Before 2.0 | Previous main | Polished | Refined controls |
| --- | ---: | ---: | ---: | ---: |
| JavaScript | 137,751 | 172,549 | 177,375 | 182,825 |
| CSS | 24,551 | 36,127 | 43,846 | 45,482 |
| HTML | 394 | 440 | 440 | 517 |
| Favicon (local SVG) | 0 | 0 | 0 | 820 |
| Initial theme script | 0 | 239 | 239 | 239 |
| Bundled license notices | 7,718 | 7,718 | 7,718 | 7,718 |
| **Embedded total** | **170,414** | **217,073** | **229,618** | **237,601** |

No additional runtime dependency or font assets are shipped. The 820-byte
SVG favicon uses the existing licensed Lucide Vault glyph.
The screenshots are documentation, not embedded resources.

## Real service screenshots

These captures come from Playwright against built embedded Go services and
their production-handler fixtures. Fixture accounts, nodes and storage data are
synthetic; About captures the browser fixture's linked test version and revision,
not a production release. The QR fixture uses the actual pinned upstream
terminal encoder output for synthetic tokens, not live login credentials.
WebP conversions are lossless.

| Screen | Capture |
| --- | --- |
| First-time setup | [Create administrator](setup.webp), [Wizard](wizard.webp) |
| Login | [Administrator sign in](login.webp) |
| Overview | [Daily dashboard, populated light](daily-overview-light.webp), [Dark](daily-overview-dark.webp), [简体中文](overview-zh-CN.webp), [Empty-state light](overview-1920-light.webp), [Dark](overview-1920-dark.webp) |
| Mobile | [Light](overview-390-light.webp), [Dark](overview-390-dark.webp), [Drawer](mobile-drawer.webp), [Daily drawer](daily-drawer.webp) |
| Download tasks | [Desktop](tasks-desktop.webp), [Mobile](tasks-mobile.webp) |
| Proxy | [Connection](daily-proxy-connection.webp), [Node list](proxy-nodes.webp) |
| Telegram | [Account](daily-telegram.webp), [Phone prompt](telegram-phone.webp), [QR prompt](telegram-qr.webp), [Bot](daily-bot.webp), [Sign-out confirmation](daily-confirmation.webp) |
| Storage and archive | [Whole page](storage-archive.webp), [Mount status](storage-mounts.webp), [Approvals](storage-requests.webp), [Mobile](daily-storage-mobile.webp) |
| Staging | [Daily form](daily-staging.webp), [Form after save](staging.webp), [Idle](staging-idle.webp), [Loading](staging-loading.webp), [Saved](staging-saved.webp) |
| Refined controls | [Capacity menu dark](select-1280-dark.webp), [Light](select-1280-light.webp), [Mobile](select-390-dark.webp), [Toolbar desktop](toolbar-1280.webp), [Toolbar mobile](toolbar-390.webp) |
| Additional management pages | [Authorized users](daily-users.webp), [Environment checks](daily-checks.webp), [Services](daily-services.webp) |
| System logs | [Desktop](system-logs.webp), [Mobile](system-logs-mobile.webp) |
| About | [Desktop](about-desktop.webp), [Mobile](about-mobile.webp), [简体中文](about-zh-CN.webp) |
| Before this polish (previous main) | [Overview](https://github.com/100pangci/TeleVault/blob/7a9c589888eed7e4623c55f19f54f772f6a027d3/docs/webui/overview-1920-dark.webp), [About](https://github.com/100pangci/TeleVault/blob/7a9c589888eed7e4623c55f19f54f772f6a027d3/docs/webui/about-desktop.webp), [Storage](https://github.com/100pangci/TeleVault/blob/7a9c589888eed7e4623c55f19f54f772f6a027d3/docs/webui/storage-archive.webp) |
| Before 2.0 (rebuilt baseline) | [Overview](before-overview.webp), [Tasks](before-tasks-desktop.webp), [Storage](before-storage-archive.webp) |

![Daily dashboard — light](daily-overview-light.webp)

![Daily dashboard — dark](daily-overview-dark.webp)

![System events](system-logs.webp)

## Reproduce the acceptance

```sh
cd web
npm ci
npm run build
npx playwright install --with-deps chromium
npm test
cd ..
go mod verify
go vet ./...
bash scripts/fetch-tdl.sh /tmp/televault-tdl
TDL_TEST_BINARY=/tmp/televault-tdl/tdl go test -race -count=1 -timeout 8m ./...
```

The existing tests are retained. The responsive regression exercises all 13
management pages at 5 viewport sizes × 3 languages × 2 explicit themes
(390 page combinations), system theme changes, keyboard focus, contrast and
strict CSP/off-origin checks. Geometry assertions compare real browser bounding
boxes during staged saves, unit changes and toast display, shared dashboard
tracks and About card height. The daily-management fixture additionally checks
mounts and approvals precede configuration, mobile metric alignment, drawer
placement and confirmation dialog focus, and captures all management regions.
The select regression verifies theme-selected colors, viewport bounds, stable
field geometry, error visibility, exact conversions, compact toolbar geometry,
and keyboard cancellation, selection and focus restoration.
Sidebar tests sample every render frame during
collapse and expansion in all three languages. QR tests compare all modules
against upstream bitmaps, verify image decoding, rotation and page reload.
Additional tests cover exact capacity conversions, historical usage, durable event storage,
rotation, filtering, security, and log export. The browser test server embeds
the built Vite assets in the actual Go application.

The existing OCI workflow runs real container smoke tests, Compose and rootless
Podman propagation, and publishes browser captures as `webui-browser-results`.
Docker and Podman are not installed in the local UI validation environment;
follow the independently verifiable [Actions](https://github.com/100pangci/TeleVault/actions)
run for container acceptance and publication.
