import { test, expect, type Page } from "@playwright/test";
import { spawn, execFileSync, type ChildProcess } from "node:child_process";
import { randomUUID } from "node:crypto";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { navigateUI, revealNav, chooseSelect } from "./browser-ui";

const exe = join(
  mkdtempSync(join(tmpdir(), "tv-storage-")),
  process.platform === "win32" ? "storage.exe" : "storage",
);
let app: ChildProcess | undefined, url: string;

const nav = navigateUI;

test.beforeAll(() => {
  test.setTimeout(240000);
  execFileSync("go", ["test", "-c", "-o", exe, "../internal/vault"]);
});
test.beforeEach(async ({ page }) => {
  app = spawn(exe, ["-test.run=^TestBrowserStorageServer$"], {
    env: {
      ...process.env,
      TV_TEST_STORAGE: "1",
      TV_SETUP_TOKEN: "test-setup-token-01234567890123456789",
    },
  });
  const lines = createInterface({ input: app.stdout! });
  url = (await lines[Symbol.asyncIterator]().next()).value as string;
  expect(url).toMatch(/^http:\/\/127\.0\.0\.1:\d+$/);
  await page.goto(url);
  await chooseSelect(page, page.getByLabel("Language"), "en");
  await page
    .getByLabel(/Setup token/)
    .fill("test-setup-token-01234567890123456789");
  await page.getByLabel(/Admin password/).fill(randomUUID());
  await page.getByRole("button", { name: "Create administrator" }).click();
  await expect(page.locator("nav")).toBeVisible();
  const response = page.waitForResponse((r) =>
    r.url().endsWith("/api/storage"),
  );
  await nav(page, "Storage targets");
  await response;
});
test.afterEach(() => {
  app?.kill();
  app = undefined;
});

test("storage state, files and multilingual labels", async ({ page }) => {
  await expect(page.getByTestId("target")).toHaveCount(3);
  await expect(page.getByTestId("status")).toHaveCount(3);
  await expect(
    page.getByTestId("status").filter({ hasText: "media" }),
  ).toContainText("Ready");
  await expect(
    page.getByTestId("status").filter({ hasText: "offline" }),
  ).toContainText("Not ready");
  await expect(page.getByTestId("request")).toHaveCount(2);
  await expect(
    page.getByTestId("request").filter({ hasText: "req-pending" }),
  ).toContainText("Pending");
  for (const [name, state] of [
    ["clip.mp4", "Staged"],
    ["photo.jpg", "Awaiting archive confirmation"],
    ["album.zip", "Archiving"],
    ["document.pdf", "Completed"],
  ])
    await expect(
      page.getByTestId("file").filter({ hasText: name }),
    ).toContainText(state);

  await expect(
    page.getByTestId("file").filter({ hasText: "long-file-".repeat(20) }),
  ).toBeVisible();
  await page.screenshot({
    animations: "disabled",
    path: test.info().outputPath("storage-archive.png"),
    fullPage: true,
  });
  await page
    .locator("#storage-mounts")
    .screenshot({ path: test.info().outputPath("storage-mounts.png") });
  await page
    .locator("#storage-requests")
    .screenshot({ path: test.info().outputPath("storage-requests.png") });

  await page.setViewportSize({ width: 375, height: 760 });
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth),
  ).toBeLessThanOrEqual(375);

  await chooseSelect(page, page.getByLabel("Language"), "zh-CN");
  await revealNav(page);
  await expect(
    page.getByRole("button", { name: "存储目标", exact: true }),
  ).toBeVisible();
  await page.getByRole("button", { name: "Menu", exact: true }).click();
  await expect(
    page.getByTestId("status").filter({ hasText: "offline" }),
  ).toContainText("不可用");
  await expect(
    page.getByTestId("file").filter({ hasText: "clip.mp4" }),
  ).toContainText("已暂存");
  await chooseSelect(page, page.getByLabel("Language"), "zh-TW");
  await revealNav(page);
  await expect(
    page.getByRole("button", { name: "儲存目標", exact: true }),
  ).toBeVisible();
  await page.getByRole("button", { name: "Menu", exact: true }).click();
});

test("targets validate paths and mount details before saving", async ({
  page,
}) => {
  await page.getByRole("button", { name: "Add target" }).click();
  const card = page.getByTestId("target").nth(3);
  await expect(card.getByLabel("Name")).toHaveValue("media2");
  await card.getByLabel("Name").fill("bad name");
  await expect(card).toContainText("Name must be 1–64 letters");
  await expect(
    page.getByRole("button", { name: "Save targets" }),
  ).toBeDisabled();
  await card.getByLabel("Name").fill("extra");
  await chooseSelect(page, card.getByLabel("Strategy"), "mount_confirm");
  await expect(card.getByLabel("Path")).toHaveValue("/archive/extra");
  await expect(card).toContainText("Mount strategies require a major:minor");
  await expect(card).toContainText("Mount strategies require a filesystem");
  await card.getByLabel("Path").fill("/archive");
  await expect(card).toContainText("subdirectory below /archive");
  await card.getByLabel("Path").fill("/archive/extra");
  await card.getByLabel("Device").fill("bad");
  await expect(card).toContainText("major:minor");
  await card.getByLabel("Device").fill("8:3");
  await card.getByLabel("Filesystem").fill("xfs");
  await expect(
    page.getByRole("button", { name: "Save targets" }),
  ).toBeEnabled();
  const response = page.waitForResponse((r) =>
    r.url().endsWith("/api/storage_save"),
  );
  await page.getByRole("button", { name: "Save targets" }).click();
  await response;
  await expect(page.getByRole("status")).toHaveText("Targets saved");
  await expect(page.getByTestId("target")).toHaveCount(4);
  await expect(
    page.getByTestId("status").filter({ hasText: "extra" }),
  ).toContainText("Ready");
});

test("requests can be approved, declined and retried", async ({ page }) => {
  const pending = page
    .getByTestId("request")
    .filter({ hasText: "req-pending" });
  await pending.getByRole("button", { name: "Confirm" }).click();
  await expect(pending).toContainText("Approved");
  await pending.getByRole("button", { name: "Undo approval" }).scrollIntoViewIfNeeded();
  await expect(pending.getByRole("timer")).toHaveText(/Archiving starts in [1-5] s/);
  await expect(pending.getByRole("button", { name: "Cancel archive batch" })).toHaveCount(0);
  await pending.getByRole("button", { name: "Undo approval" }).click();
  const cancelled = page.getByTestId("request").filter({ hasText: "Cancelled" });
  await expect(cancelled).toContainText("Staged files are retained");
  await expect(cancelled).toContainText("New downloads are unaffected");
  await cancelled.getByRole("button", { name: "Retry" }).click();
  await expect(cancelled).toHaveCount(0);

  const declined = page
    .getByTestId("request")
    .filter({ hasText: "req-decline" });
  await declined.getByRole("button", { name: "Decline" }).click();
  await expect(declined).toContainText("Declined");
  await declined.getByRole("button", { name: "Retry" }).click();
  // Retry clears the refusal. Only the worker can issue a fresh request ID.
  await expect(declined).toHaveCount(0);
});

test("a hidden undo button cannot start the window and failed acknowledgements retry", async ({ page }) => {
  const card = page.getByTestId("request").filter({ hasText: "req-pending" });
  let attempts = 0;
  await page.route("**/api/storage_undo_ready", async (route) => {
    attempts++;
    expect(route.request().postDataJSON().ID).toBe("req-pending");
    if (attempts === 1) await route.fulfill({ status: 409, body: "busy" });
    else await route.continue();
  });
  await card.evaluate((el) => {
    el.addEventListener("click", () => { el.style.display = "none"; }, { once: true });
  });
  await card.getByRole("button", { name: "Confirm" }).click();
  await expect(card).toContainText("Approved");
  // Longer than the old decision-based deadline.
  await page.waitForTimeout(5100);
  expect(attempts).toBe(0);
  await expect(card.locator('[role="timer"]')).toHaveCount(0);
  await card.evaluate((el) => { el.style.removeProperty("display"); });
  const undo = card.getByRole("button", { name: "Undo approval" });
  await undo.scrollIntoViewIfNeeded();
  await expect(card.getByRole("timer")).toHaveText(/Archiving starts in [1-5] s/);
  expect(attempts).toBeGreaterThanOrEqual(2);
  await undo.click();
  await expect(page.getByTestId("request").filter({ hasText: "Cancelled" })).toHaveCount(1);
});

test("closing before render with no bot revokes only the approved batch", async ({ page, context }) => {
  test.setTimeout(50000);
  const card = page.getByTestId("request").filter({ hasText: "req-pending" });
  let renders = 0;
  page.on("request", (req) => {
    if (req.url().endsWith("/api/storage_undo_ready")) renders++;
  });
  // Drop the response after the real server commits, before Vue can render.
  await page.route("**/api/storage_confirm", async (route) => {
    const response = await route.fetch();
    expect(response.ok()).toBeTruthy();
    await route.abort();
  });
  const failed = page.waitForEvent("requestfailed", (req) => req.url().endsWith("/api/storage_confirm"));
  await card.getByRole("button", { name: "Confirm" }).click();
  const request = await failed;
  const headers = { "X-CSRF": request.headers()["x-csrf"], "Content-Type": "application/json" };
  await page.close();
  expect(renders).toBe(0);
  async function requests() {
    const res = await context.request.post(url + "/api/storage", { headers, data: {} });
    expect(res.ok()).toBeTruthy();
    return (await res.json()).Requests;
  }
  expect(await requests()).toContainEqual(expect.objectContaining({ ID: "req-pending", UndoPending: "web" }));
  await expect.poll(requests, { timeout: 37000, intervals: [29000, 1000] }).toEqual(
    expect.arrayContaining([
      expect.objectContaining({ ID: "held:req-pending", State: "cancelled", Count: 2 }),
      expect.objectContaining({ ID: "req-decline", State: "pending" }),
    ]),
  );
});

test("approval countdown expires into ordinary batch cancellation", async ({ page }) => {
  const card = page.getByTestId("request").filter({ hasText: "req-pending" });
  await card.getByRole("button", { name: "Confirm" }).click();
  await expect(card.getByRole("button", { name: "Undo approval" })).toBeVisible();
  await card.getByRole("button", { name: "Undo approval" }).scrollIntoViewIfNeeded();
  const cancel = card.getByRole("button", { name: "Cancel archive batch" });
  await expect(cancel).toBeVisible({ timeout: 9000 });
  await expect(card.getByRole("timer")).toHaveCount(0);
  await cancel.click();
  await expect(page.getByTestId("request").filter({ hasText: "Cancelled" })).toHaveCount(1);
});

test("archive decisions are localized separately from genuine storage errors", async ({
  page,
}) => {
  await nav(page, "Tasks");
  const pending = page.locator(".task-entry").filter({ hasText: "photo.jpg" });
  const declined = page
    .locator(".task-entry")
    .filter({ hasText: "declined-task" });
  const offline = page
    .locator(".task-entry")
    .filter({ hasText: "offline-task" });
  await expect(pending.locator(".status-badge")).toHaveText(
    "Awaiting archive confirmation",
  );
  await expect(declined.locator(".status-badge")).toHaveText(
    "Archive deferred",
  );
  await expect(offline.locator(".status-badge")).toHaveText(
    "Waiting for volume",
  );
  await expect(offline).toContainText("Storage unavailable.");
  await pending.locator("summary").click();
  await expect(pending.locator(".task-detail")).toContainText(
    "Waiting for archive confirmation. Files are staged.",
  );
  await expect(pending.locator(".task-detail [role=alert]")).toHaveCount(0);
  await chooseSelect(page, page.getByLabel("Language"), "zh-CN");
  await expect(pending.locator(".status-badge").first()).toHaveText(
    "等待确认归档",
  );
  await expect(declined).toContainText("本次挂载已暂缓归档");
  await expect(offline).toContainText("存储服务不可用");
  await chooseSelect(page, page.getByLabel("Language"), "zh-TW");
  await expect(pending.locator(".status-badge").first()).toHaveText(
    "等待確認歸檔",
  );
  await expect(declined).toContainText("本次掛載已暫緩歸檔");
  await expect(offline).toContainText("儲存服務無法使用");
});

test("refuse one deferred task in Tasks and restore only by explicit retry", async ({ page }) => {
  const batch = page.getByTestId("request").filter({ hasText: "req-decline" });
  await batch.getByRole("button", { name: "Decline" }).click();
  await expect(batch).toContainText("Declined");
  await nav(page, "Tasks");
  const entry = page.locator(".task-entry").filter({ hasText: "declined-task" });
  await entry.locator("summary").click();
  await expect(entry).toContainText("deferred.mp4");
  await expect(entry.getByRole("button", { name: "Refuse archive" })).toBeVisible();
  await chooseSelect(page, page.getByLabel("Language"), "zh-TW");
  await expect(entry.getByRole("button", { name: "拒絕歸檔" })).toBeVisible();
  await chooseSelect(page, page.getByLabel("Language"), "zh-CN");
  await expect(entry.locator("summary")).toContainText("已暂缓归档");
  const refuse = entry.getByRole("button", { name: "拒绝归档", exact: true });
  const archive = entry.getByRole("button", { name: "立即归档", exact: true });
  await expect(archive).toBeVisible();
  await expect(refuse).toBeVisible();
  await entry.screenshot({ path: test.info().outputPath("task-refuse-zh.png") });
  await refuse.click();
  await expect(entry.locator("summary")).toContainText("已拒绝归档");
  await expect(refuse).toHaveCount(0);
  await expect(entry).toContainText("deferred.mp4");
  await expect(entry.locator("[role=alert]")).toHaveCount(0);
  await chooseSelect(page, page.getByLabel("Language"), "en");
  await page.getByRole("button", { name: "Archive all", exact: true }).click();
  const response = page.waitForResponse((r) => r.url().endsWith("/api/tasks/archive_all"));
  await page.getByRole("dialog").getByRole("button", { name: "Confirm action" }).click();
  expect(await (await response).json()).toEqual({ Tasks: 3, Files: 2, Targets: 2 });
  await expect(entry.locator("summary")).toContainText("Archive refused");
  await entry.getByRole("button", { name: "Archive now" }).click();
  await expect(entry.getByRole("button", { name: "Refuse archive" })).toBeVisible();
  await expect(entry.locator("summary")).not.toContainText("Archive refused");
  await expect(entry).toContainText("deferred.mp4");
});

test("clear staging previews all pages and requires confirmation", async ({ page }) => {
  await nav(page, "Tasks");
  await chooseSelect(page, page.getByLabel("Filter"), "COMPLETED");
  const clear = page.getByRole("button", { name: "Clear all staging" });
  const dialog = page.getByRole("dialog");
  await clear.click();
  await expect(dialog).toContainText("1 tasks, 1 files");
  const cancelled = page.waitForResponse(r => r.url().endsWith("/api/tasks/clear_cancel"));
  await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
  expect((await cancelled).ok()).toBeTruthy();
  await clear.click();
  await expect(dialog).toContainText("1 tasks, 1 files");
  const done = page.waitForResponse(r => r.url().endsWith("/api/tasks/clear_confirm"));
  await dialog.getByRole("button", { name: "Confirm action" }).click();
  expect(await (await done).json()).toMatchObject({ tasks: 1, files: 1, bytes: 1048576 });
  await expect(page.getByRole("status")).toContainText("Cleared 1 files");
  await expect(page.locator(".task-entry")).toHaveCount(2);
  await clear.click();
  await expect(page.getByRole("status")).toContainText("Nothing to clear");
});

test("archive all operates across task filters without approving mounts", async ({
  page,
}) => {
  const request = page
    .getByTestId("request")
    .filter({ hasText: "req-decline" });
  await request.getByRole("button", { name: "Decline" }).click();
  await expect(request).toContainText("Declined");
  await nav(page, "Tasks");
  await chooseSelect(page, page.getByLabel("Filter"), "COMPLETED");
  await expect(page.locator(".task-entry")).toHaveCount(2);
  await page.getByRole("button", { name: "Archive all", exact: true }).click();
  await expect(page.getByRole("dialog")).toContainText(
    "across all filters and pages",
  );
  await page
    .getByRole("dialog")
    .getByRole("button", { name: "Cancel", exact: true })
    .click();
  await expect(page.getByRole("dialog")).not.toBeVisible();
  await page.getByRole("button", { name: "Archive all", exact: true }).click();
  const response = page.waitForResponse((r) =>
    r.url().endsWith("/api/tasks/archive_all"),
  );
  await page
    .getByRole("dialog")
    .getByRole("button", { name: "Confirm action" })
    .click();
  expect(await (await response).json()).toEqual({
    Tasks: 4,
    Files: 3,
    Targets: 3,
  });
  await expect(page.getByRole("status")).toContainText(
    "Archive requested: 4 tasks",
  );
  await nav(page, "Storage targets");
  await expect(
    page.getByTestId("request").filter({ hasText: "req-decline" }),
  ).toHaveCount(0);
  await expect(
    page.getByTestId("request").filter({ hasText: "req-pending" }),
  ).toContainText("Pending");
});

test("historical usage and paginated event history", async ({ page }) => {
  await nav(page, "Overview");
  await expect(page.locator(".usage-metric").first()).toContainText("5.0 MiB");
  await expect(page.locator(".usage-metric").last()).toContainText("2.0 MiB");
  await nav(page, "System logs");
  await expect(page.locator(".log-entry")).toHaveCount(100);
  const scroller = page.locator(".log-scroll");
  await scroller.evaluate((e) => (e.scrollTop = 0));
  const session = await (await page.request.get(url + "/api/session")).json();
  const response = await page.request.post(url + "/api/tasks/archive_all", {
    data: {},
    headers: { "X-CSRF": session.CSRF },
  });
  expect(response.ok()).toBe(true);
  await expect(page.getByRole("button", { name: "Resume live" })).toBeVisible({
    timeout: 10000,
  });
  expect(await scroller.evaluate((e) => e.scrollTop)).toBe(0);
  await page.getByRole("button", { name: "Resume live" }).click();
  await expect(scroller).toContainText("Bulk archive requested");
  await page.getByRole("button", { name: "Load older events" }).click();
  await expect(page.locator(".log-entry")).toHaveCount(124);
  await expect(page.getByRole("button", { name: "Resume live" })).toBeVisible();
  await expect(page.locator(".log-scroll")).toContainText(
    "Management service started",
  );
});

test("daily dashboard and storage prioritize operations on desktop and mobile", async ({
  page,
}) => {
  const closeEnough = (a: number, b: number) =>
    expect(Math.abs(a - b)).toBeLessThan(0.1);
  const settle = async () => {
    await page.evaluate(() => window.scrollTo(0, 0));
    await page.waitForFunction(
      () =>
        window.scrollY === 0 && !document.querySelector(".page-enter-active"),
    );
  };
  await page.setViewportSize({ width: 1920, height: 1080 });
  await chooseSelect(page, page.getByLabel("Theme"), "light");
  await settle();
  await expect(page.getByTestId("setup-progress")).toHaveCount(0);
  const mounts = page.locator("#storage-mounts");
  const requests = page.locator("#storage-requests");
  const targets = page.locator("#storage-targets");
  const m = (await mounts.boundingBox())!;
  const r = (await requests.boundingBox())!;
  const c = (await targets.boundingBox())!;
  closeEnough(m.y, r.y);
  closeEnough(m.height, r.height);
  expect(c.y).toBeGreaterThan(m.y + m.height);
  await page.screenshot({
    path: test.info().outputPath("daily-storage.png"),
    animations: "disabled",
    fullPage: true,
  });

  await page.setViewportSize({ width: 1280, height: 900 });
  for (const [name, filename] of [
    ["Connect v2rayN", "daily-proxy-connection"],
    ["Telegram account", "daily-telegram"],
    ["Telegram Bot", "daily-bot"],
    ["Authorized users", "daily-users"],
    ["Staging", "daily-staging"],
    ["Environment checks", "daily-checks"],
    ["Services", "daily-services"],
  ]) {
    await nav(page, name);
    await expect(page.locator("h1")).toHaveText(name);
    await settle();
    await expect(page.getByTestId("setup-progress")).toHaveCount(0);
    await page.screenshot({
      path: test.info().outputPath(filename + ".png"),
      animations: "disabled",
      fullPage: true,
    });
    if (name === "Telegram account") {
      const signout = page.getByRole("button", { name: "Sign out locally" });
      await signout.click();
      const dialog = page.getByRole("dialog");
      await expect(dialog).toBeVisible();
      await expect(
        dialog.getByRole("button", { name: "Cancel" }),
      ).toBeFocused();
      await page.screenshot({
        path: test.info().outputPath("daily-confirmation.png"),
        animations: "disabled",
      });
      await dialog.getByRole("button", { name: "Cancel" }).click();
      await expect(dialog).not.toBeVisible();
      await expect(signout).toBeFocused();
    }
  }
  await page.setViewportSize({ width: 1920, height: 1080 });
  await nav(page, "Overview");
  await expect(page.locator(".usage-metric").first()).toContainText("5.0 MiB");
  await expect(page.locator(".usage-metric").last()).toContainText("2.0 MiB");
  await expect(page.locator(".dashboard-storage .data-row")).toHaveCount(3);
  await settle();
  expect(
    (await page.locator(".dashboard-storage").boundingBox())!.y,
  ).toBeLessThan(600);
  await page.screenshot({
    path: test.info().outputPath("daily-overview-light.png"),
    animations: "disabled",
    fullPage: true,
  });
  await chooseSelect(page, page.getByLabel("Theme"), "dark");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await page.screenshot({
    path: test.info().outputPath("daily-overview-dark.png"),
    animations: "disabled",
    fullPage: true,
  });

  // Preserve the two-column rhythm and move the mobile menu outside content.
  for (const width of [390, 320]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 640 });
    const main = (await page.locator(".main-content").boundingBox())!;
    const bar = (await page.locator(".app-bar").boundingBox())!;
    const menu = page.getByRole("button", { name: "Menu", exact: true });
    const button = (await menu.boundingBox())!;
    expect(button.y + button.height).toBeLessThanOrEqual(bar.y + bar.height);
    expect(main.y).toBeGreaterThanOrEqual(bar.y + bar.height);
    for (const selector of [
      ".metric-grid > .metric-card",
      ".usage-grid > .usage-metric",
    ]) {
      // Compare both cards in the same layout frame, not across a live update.
      const [first, second] = await page
        .locator(selector)
        .evaluateAll((cards) =>
          cards.slice(0, 2).map((card) => {
            const { x, y, width, height } = card.getBoundingClientRect();
            return { x, y, width, height };
          }),
        );
      closeEnough(first.y, second.y);
      closeEnough(first.height, second.height);
      expect(second.x).toBeGreaterThan(first.x + first.width);
    }
    await menu.click();
    await expect(page.locator("nav")).toBeVisible();
    await expect(menu).toHaveAttribute("aria-expanded", "true");
    const drawer = (await page.locator("nav").boundingBox())!;
    closeEnough(drawer.y, bar.y + bar.height);
    if (width === 390)
      await page.screenshot({
        path: test.info().outputPath("daily-drawer.png"),
        animations: "disabled",
      });
    await page.keyboard.press("Escape");
    await expect(menu).toHaveAttribute("aria-expanded", "false");
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth),
    ).toBeLessThanOrEqual(width);
  }
  await nav(page, "Storage targets");
  await settle();
  expect((await requests.boundingBox())!.y).toBeGreaterThan(
    (await mounts.boundingBox())!.y + (await mounts.boundingBox())!.height,
  );
  expect((await targets.boundingBox())!.y).toBeGreaterThan(
    (await requests.boundingBox())!.y + (await requests.boundingBox())!.height,
  );
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth),
  ).toBeLessThanOrEqual(320);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.screenshot({
    path: test.info().outputPath("daily-storage-mobile.png"),
    animations: "disabled",
    fullPage: true,
  });
});
