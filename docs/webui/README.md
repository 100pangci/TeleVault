# TeleVault WebUI — design system and acceptance

## Design

The WebUI uses Material 3 Expressive-inspired shape, surface, color and state
hierarchies with **Beer CSS 5.0.3** (MIT), pinned in `package-lock.json`.
The upstream release source was inspected at
[`v5.0.3`](https://github.com/beercss/beercss/tree/v5.0.3), including its
[module documentation](https://github.com/beercss/beercss/blob/v5.0.3/docs/MODULES.md)
and emitted CSS. Material guidance: [Material 3](https://m3.material.io/).

Only the global settings, button, card and dialog CSS modules are imported.
The font module, loader, Beer CSS JavaScript and dynamic color generator are
not imported; native form fields and a native linear progress element use the
same tokens. The npm package's dynamic-color dependency is not bundled.
Vite generates the embedded MIT and ISC notices. No external fonts, remote
resources, inline styles or CSP exceptions are required.

- `style.css`: light/dark semantic Material color roles, typography, spacing,
  shape, elevation, focus, control and responsive layout tokens.
- `theme.ts`: persisted system/light/dark preferences and system-change handling.
- `AppShell.vue`: grouped desktop navigation, collapsible rail and mobile
  bottom-accessible drawer; language/theme controls and logout.
- `PageHeader.vue`, `StatusBadge.vue`, `MetricCard.vue`, `ProgressBar.vue`,
  `EmptyState.vue`, `ConfirmDialog.vue`: reused UI primitives.
- `Dashboard.vue`: real snapshot metrics, connection and mount status,
  activity and recent errors; no invented charts or time series.
- `Queue.vue`: structured expandable rows and mobile cards, state filter,
  refresh, paging, details and existing state-dependent task actions.
- `Storage.vue`: four jump-linked sections with target editing, verified
  capacity and mount states, request decisions, progress and records.
- `App.vue`: administrator access, durable setup cursor, proxy nodes,
  Telegram sessions and bot, authorization, staging, environment and service
  management. No backend endpoint, persistence schema, CSP or archive policy
  changes.

`Settings.Step` is the persisted setup cursor. A successful service start
writes step 10. Normal management saves preserve that value when stopped;
the completed cursor does not revert to setup simply because a service is
offline. Legacy provisioned configurations can have `Enabled=true` before
step 10. Step 10 alone cannot distinguish "ready to start" from "previously
started and stopped"; both use the service-management page and the existing
server-side start checks. No extra migration or browser-only setup flag is
needed. Rollback uses the server's original revision and recovery behavior.

## Build size

Measured using the same Node 24 / Vite production build and the original
main at `800d8365ed0792cac0afbac85c73294b3e52f48e`. Raw byte counts, not
filesystem allocation:

| Artifact | Before (bytes) | After (bytes) |
| --- | ---: | ---: |
| JavaScript | 105,502 | 134,718 |
| CSS | 3,979 | 24,032 |
| HTML | 394 | 394 |
| Bundled license notices | 6,625 | 7,718 |
| **Total embedded files** | **116,500** | **166,862** |

Vite-reported compressed JS + CSS: 40.35 + 1.53 kB before, 49.42 + 6.05 kB
after. No additional image, font, or JavaScript chunks are shipped.
The screenshots below are documentation only, outside the embedded bundle.

## Screenshots

All images are actual Playwright captures of the built Go service or its
existing production-handler test fixtures (not generated mockups).
The proxy, Telegram and archive fixtures use synthetic test accounts/nodes
and storage data; the QR fixture emits a placeholder bitmap rather than a
live login token. WebP conversions are lossless.

| Screen | Capture |
| --- | --- |
| First-time setup | [Create administrator](setup.webp), [Wizard](wizard.webp) |
| Login | [Administrator sign in](login.webp) |
| Overview | [Desktop light](overview-1920-light.webp), [Desktop dark](overview-1920-dark.webp) |
| Mobile | [Light](overview-390-light.webp), [Dark](overview-390-dark.webp) |
| Download tasks | [Desktop](tasks-desktop.webp), [Mobile](tasks-mobile.webp) |
| Proxy nodes | [Node list, long node name](proxy-nodes.webp) |
| Telegram | [Phone prompt](telegram-phone.webp), [QR prompt](telegram-qr.webp) |
| Storage and archive | [Whole page](storage-archive.webp), [Mount status](storage-mounts.webp), [Approvals](storage-requests.webp) |

![Dashboard — light](overview-1920-light.webp)

![Dashboard — dark](overview-1920-dark.webp)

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

All existing functional browser assertions are retained, adapting the
navigation helper to the mobile drawer and confirming the new destructive
operation dialogs. Additional checks include the offline bundle, stopped
setup cursor, exact byte limits, long node/file names, keyboard navigation,
focus visibility, persisted and system themes, and all 11 pages at 5 viewport
sizes × 3 languages × 2 explicit themes (330 page combinations). Theme
role pairs meet a minimum 4.5:1 contrast ratio. Browser tests fail on
JavaScript errors, CSP violations or off-origin resource requests in the
responsive regression. The original Go tests and race validation also run
with the checksum-verified upstream tdl binary.

The existing OCI workflow runs real container smoke tests, Compose and
rootless Podman propagation, and publishes Playwright captures as
`webui-browser-results`. Docker/Podman are not installed in the local UI
validation environment; workflow status is independently verifiable in
[Actions](https://github.com/100pangci/TeleVault/actions).
